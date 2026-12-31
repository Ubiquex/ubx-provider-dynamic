package offline

import (
	"encoding/binary"
	"errors"
	"fmt"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"syscall"
)

// again runs this test binary once more, in a network of its own.
func again() (int, bool) {
	cmd := exec.Command("/proc/self/exe", os.Args[1:]...)
	cmd.Env = append(os.Environ(), inside+"=1")
	cmd.Stdin, cmd.Stdout, cmd.Stderr = os.Stdin, os.Stdout, os.Stderr
	cmd.SysProcAttr = &syscall.SysProcAttr{
		Cloneflags:  syscall.CLONE_NEWUSER | syscall.CLONE_NEWNET | syscall.CLONE_NEWNS,
		UidMappings: []syscall.SysProcIDMap{{ContainerID: 0, HostID: os.Getuid(), Size: 1}},
		GidMappings: []syscall.SysProcIDMap{{ContainerID: 0, HostID: os.Getgid(), Size: 1}},
		Pdeathsig:   syscall.SIGKILL,
	}
	// Ubuntu lets a program make such a network, and then change nothing in it.
	try := *cmd
	try.Path, try.Args, try.Stdout, try.Stderr = "/bin/sh", []string{"sh", "-c", "ip link set lo up"}, nil, nil
	if out, err := try.CombinedOutput(); err != nil {
		why = fmt.Errorf("make one: %w %s(on Ubuntu: sysctl -w kernel.apparmor_restrict_unprivileged_userns=0)", err, out)
		return 0, false
	}
	err := cmd.Run()
	var exit *exec.ExitError
	switch {
	case errors.As(err, &exit):
		return exit.ExitCode(), true
	case err != nil:
		why = err
		return 0, false
	}
	return 0, true
}

// begin makes every address one of this machine, and starts to listen.
func begin() error {
	for _, args := range [][]string{{"link", "set", "lo", "up"}, {"route", "add", "local", "0.0.0.0/0", "dev", "lo"}} {
		if out, err := exec.Command("ip", args...).CombinedOutput(); err != nil {
			return fmt.Errorf("ip %s: %w: %s", strings.Join(args, " "), err, out)
		}
	}
	if err := ownNames(); err != nil {
		return fmt.Errorf("a file for the names: %w", err)
	}
	if err := hide(); err != nil {
		return fmt.Errorf("hide the programs with a login: %w", err)
	}
	if err := watch(); err != nil {
		return fmt.Errorf("watch the network: %w", err)
	}
	return serve()
}

// ownNames is that every program in here asks answerNames, and nobody else. The
// resolv.conf of a machine can have a domain that is tried behind each name, and
// its nsswitch.conf can say to ask a daemon through a socket, which is outside. Only
// this process and what it starts see these files.
func ownNames() error {
	if err := syscall.Mount("", "/", "", syscall.MS_REC|syscall.MS_PRIVATE, ""); err != nil {
		return err
	}
	for at, text := range map[string]string{"/etc/resolv.conf": "nameserver 127.0.0.1\n", "/etc/nsswitch.conf": "hosts: files dns\n"} {
		if _, err := os.Stat(at); errors.Is(err, os.ErrNotExist) {
			continue // the same is meant then
		}
		f, err := os.CreateTemp("", "names-")
		if err != nil {
			return err
		}
		defer os.Remove(f.Name())
		_, err = f.WriteString(text)
		if err := errors.Join(err, f.Chmod(0o644), f.Close(), syscall.Mount(f.Name(), at, "", syscall.MS_BIND, "")); err != nil {
			return fmt.Errorf("%s: %w", at, err)
		}
	}
	return nil
}

// hide is that programs aren't in the PATH in here, wherever a test sets it to. In
// their place is something that can't be started, for this process and its children.
func hide() error {
	for _, dir := range append(filepath.SplitList(os.Getenv("PATH")), "/usr/local/bin", "/usr/bin", "/bin") {
		for _, name := range programs {
			at, err := exec.LookPath(filepath.Join(dir, name))
			if err != nil {
				continue
			}
			if err := syscall.Mount("/dev/null", at, "", syscall.MS_BIND, ""); err != nil {
				return fmt.Errorf("%s: %w", at, err)
			}
		}
	}
	return nil
}

var (
	mu    sync.Mutex
	tried []string
	may   = map[string]bool{} // host:port, if a test stands in for it now
	ever  = map[string]bool{} // or did
	names = map[string]string{}
)

func note(what string) {
	mu.Lock()
	defer mu.Unlock()
	if !slices.Contains(tried, what) {
		tried = append(tried, what)
	}
}

// Tried is what something tried to reach that nobody stands in for: host:port, or a
// name that somebody looked up. It is forgotten then.
func Tried() []string {
	mu.Lock()
	defer mu.Unlock()
	out := tried
	tried = nil
	return out
}

// watch looks at every packet that begins a connection to another address than
// 127.0.0.0/8, on any port.
func watch() error {
	const all = 0x0003 // ETH_P_ALL
	fd, err := syscall.Socket(syscall.AF_PACKET, syscall.SOCK_RAW, int(htons(all)))
	if err != nil {
		return err
	}
	// The circle sends a lot to 127.0.0.0/8. The kernel leaves that out itself.
	filter := []syscall.SockFilter{
		*syscall.LsfStmt(syscall.BPF_LD|syscall.BPF_H|syscall.BPF_ABS, 12), // the kind of packet
		*syscall.LsfJump(syscall.BPF_JMP|syscall.BPF_JEQ|syscall.BPF_K, 0x0800, 0, 3),
		*syscall.LsfStmt(syscall.BPF_LD|syscall.BPF_B|syscall.BPF_ABS, 14+16), // where it goes
		*syscall.LsfJump(syscall.BPF_JMP|syscall.BPF_JEQ|syscall.BPF_K, 127, 1, 0),
		*syscall.LsfStmt(syscall.BPF_RET|syscall.BPF_K, 1<<16-1),
		*syscall.LsfStmt(syscall.BPF_RET|syscall.BPF_K, 0),
	}
	if err := syscall.AttachLsf(fd, filter); err != nil {
		return err
	}
	go func() {
		buf := make([]byte, 1<<16)
		for {
			n, from, err := syscall.Recvfrom(fd, buf, 0)
			if err != nil {
				continue
			}
			if at, ok := from.(*syscall.SockaddrLinklayer); ok && at.Pkttype == syscall.PACKET_OUTGOING {
				continue // it comes in again
			}
			if n < 14+20 || binary.BigEndian.Uint16(buf[12:]) != 0x0800 { // IPv4, and this network has no other
				continue
			}
			ip := buf[14:n]
			after := int(ip[0]&15) * 4
			to := net.IP(ip[16:20]).String()
			if strings.HasPrefix(to, "127.") || net.IP(ip[12:16]).IsUnspecified() || len(ip) < after+14 {
				continue
			}
			port := binary.BigEndian.Uint16(ip[after+2:])
			switch ip[9] {
			case syscall.IPPROTO_TCP:
				if flags := ip[after+13]; flags&0x12 != 0x02 { // SYN without ACK
					continue
				}
			case syscall.IPPROTO_UDP:
				// An answer goes to a port of its own, and a question about a name is
				// written down by its name.
				if port == 53 || binary.BigEndian.Uint16(ip[after:]) == 53 {
					continue
				}
			default:
				continue
			}
			at := fmt.Sprintf("%s:%d", to, port)
			mu.Lock()
			if name := names[to]; name != "" {
				at = fmt.Sprintf("%s:%d", name, port)
			}
			ok := ever[at] // a packet is seen later than it is sent. serve knows better
			mu.Unlock()
			if !ok {
				note(at)
			}
		}
	}()
	return nil
}

func htons(v uint16) uint16 { return v<<8 | v>>8 }

func goEnv(name string) string {
	out, err := exec.Command("go", "env", name).Output()
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(out))
}
