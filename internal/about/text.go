package about

import (
	"html"
	"regexp"
	"strings"
	"unicode"
)

var (
	tags       = regexp.MustCompile(`(?i)</?(a|abbr|b|br|code|dd|div|dl|dt|em|fullname|h[1-6]|i|important|li|note|ol|p|pre|span|strong|sup|table|tbody|td|th|thead|tr|u|ul)(\s[^<>]*)?/?>`)
	link       = regexp.MustCompile(`!?\[([^\[\]]*)\]\s?(\([^()\s]*(\([^()]*\))?[^()\s]*\)|\[[^\[\]]*\])`)
	bareLink   = regexp.MustCompile(`\s*[(<]?(https?://|www\.)[^\s)>]*[)>]?`)
	bold       = regexp.MustCompile(`\*\*([^*]+)\*\*|\b__([^_]+)__\b`)
	slanted    = regexp.MustCompile(`(^|[\s(])[*_]([^*_\s][^*_]*)[*_]([\s.,;:)]|$)`)
	lineStart  = regexp.MustCompile(`^\s*(#{1,6}|>|[-*+]|\d+\.)\s+`)
	internal   = regexp.MustCompile(`^(\(INTERNAL[^)]*\)|(?i:\[deprecated\]))\s*`)
	envelope   = regexp.MustCompile(`,? including Id, resource name, resource type, Etag`)
	dangling   = regexp.MustCompile(`(?i),?\s*(\be\.g\.|\bsuch as|\blike|\bfor example|\bsee|\bat)[,:]?\s*(["'(]\s*["')]?)?\s*([.;)]|$)`)
	paragraphs = regexp.MustCompile(`\n[ \t]*\n`)
	spaces     = regexp.MustCompile(`\s+`)

	// aside is a sentence that isn't about the thing, but about where to read more.
	aside = regexp.MustCompile(`(?i)^(for (more|additional|further|detailed|general) |for (details|information|examples?|an? (example|overview|list))\b|(please )?(see|refer|read|check|visit)\b|to learn |learn |more (info|detail)|note\b|next (id|available)|example|-- |- |\[!|this is an? (alpha|beta) )` +
		`|\b(see|refer to|read|readBackend)\b[^.]*\b(guide|documentation|docs|page|article|reference|topic)\b|https?:|more information\b|\bTODO\b|^\W*$|ETag-based|aliasing this type|example resource schema|inherit this class|^\[|^you can also|^use .* instead|^send to |providerhub resource|^(a common class|resource information|the top level .* container)\b|^\S+ .*\b(input|request|response|output|parameters)\.$|^-?\s*reserve to |used for both PUT|data transfer object|this schema is|^(the )?common (fields|properties)`)
	// request is a sentence about how one is made, and who can.
	request = regexp.MustCompile(`(?i)^(updates?|replaces?) |^(this|the) ((returned )?(api|call|endpoint|operation|method|request|response|body|result|server|caller|available)|put|post)\b|^(if|when|you|in order|provide|set|on creation|omitting|by default|only|users|use|optionally)\b|send an? (post|put|patch|get) request|\breturns? |authenticated|\bscopes?\b.*(token|endpoint)|(must|requires?|required|needs?) .*(permission|access|scope|role|admin)|permissions? (is|are|to use)|request body|is (optional|required)\b|\bresponses?\b|attribute`)
	// its is a sentence that goes on about what the one before it is about.
	its = regexp.MustCompile(`(?i)^(it|an?|each|they|its)\s`)
)

// plain is text without HTML, Markdown and links, a sentence after the other.
// entities are names that AWS's documentation fills in, and that its schemas have
// as they are in the source, such as CFNlong.
var entities = map[string]string{"AO": "OpenSearch Service", "CFN": "CloudFormation", "DDB": "DynamoDB", "GLU": "Glue",
	"EFSlong": "Elastic File System", "IAMlong": "Identity and Access Management", "KMSlong": "Key Management Service",
	"LAM": "Lambda", "LF": "Lake Formation", "MKT": "AWS Marketplace", "SYS": "Systems Manager"}

var entity = regexp.MustCompile(`\b((AO|CFN|DDB|EFS|GLU|IAM|KMS|LAM|LF|SYS)long|LAM|DDB|MKT|SYS|CFN)\b`)

func plain(text string) string {
	text = tags.ReplaceAllString(strings.ReplaceAll(text, "\r\n", "\n"), " ")
	text = html.UnescapeString(text)
	var out []string
	if at := strings.Index(text, ": * "); at > 0 { // a list in one line
		text = text[:at] + "."
	}
	text = internal.ReplaceAllString(text, "")
	for _, para := range paragraphs.Split(text, -1) {
		lines := strings.Split(strings.TrimSpace(para), "\n")
		if lineStart.MatchString(lines[0]) && len(out) > 0 {
			break // a heading or a list: what comes after it is no introduction any more
		}
		var kept []string
		for _, line := range lines {
			if lineStart.MatchString(line) && len(kept) > 0 {
				break
			}
			kept = append(kept, lineStart.ReplaceAllString(line, ""))
		}
		p := strings.Join(kept, " ")
		for link.MatchString(p) {
			p = link.ReplaceAllString(p, "$1")
		}
		p = envelope.ReplaceAllString(p, "")
		p = dangling.ReplaceAllString(bareLink.ReplaceAllString(p, ""), "$3")
		p = bold.ReplaceAllString(p, "$1$2")
		p = strings.ReplaceAll(p, "`", "")
		p = entity.ReplaceAllStringFunc(p, func(w string) string {
			if long := entities[w]; long != "" {
				return long
			}
			return entities[strings.TrimSuffix(w, "long")]
		})
		p = slanted.ReplaceAllString(p, "$1$2$3")
		p = strings.NewReplacer("\u2014", "-", "\u2013", "-", "’", "'", "“", `"`, "”", `"`, "…", "...").Replace(p)
		p = strings.TrimSpace(spaces.ReplaceAllString(p, " "))
		if p == "" {
			continue
		}
		if strings.HasSuffix(p, ":") { // what it announces is gone
			if all := split(p); len(all) < 2 {
				continue
			} else {
				p = strings.Join(all[:len(all)-1], " ")
			}
		}
		if !strings.ContainsRune(".!?", rune(p[len(p)-1])) {
			p = strings.TrimRight(p, ",;") + "."
		}
		out = append(out, p)
	}
	return strings.Join(out, " ")
}

var short = regexp.MustCompile(`(?i)(^|[\s("])(e\.g|i\.e|etc|vs|cf|no|approx|incl|resp|u\.s|inc|st)\.$`)

// split is a text in sentences.
func split(text string) []string {
	var out []string
	from := 0
	for i := 0; i < len(text); i++ {
		if !strings.ContainsRune(".!?", rune(text[i])) {
			continue
		}
		end := i + 1
		for end < len(text) && strings.ContainsRune(`)"'`, rune(text[end])) {
			end++
		}
		if end < len(text) && (text[end] != ' ' || short.MatchString(text[from:i+1]) || end+1 < len(text) && unicode.IsLower(rune(text[end+1]))) {
			continue
		}
		if s := strings.TrimSpace(text[from:end]); s != "" {
			out = append(out, s)
		}
		from = end
	}
	if s := strings.TrimSpace(text[from:]); s != "" {
		out = append(out, s+".")
	}
	return out
}

const ofAWS = `\x60*(AWS|Alexa|AWSUtility|AWSQS)::\w+::\w+\x60*`

var (
	// empties are beginnings that say nothing about the thing.
	empties = []*regexp.Regexp{
		regexp.MustCompile(`(?i)^((the )?(schema|type|resource type) )?(definition|resource type definition|resource type schema|resource schema|type schema|schema)( for| of)? ` + ofAWS + `( resource)?( type)?([.:]?\s*(- )?|( (that|which))? )`),
		regexp.MustCompile(`(?i)^(the )?` + ofAWS + `( cloudformation)?( resource)?( type)?( (that |which )?(creates?|adds?)( or (updates?|edits?))?\b|( (that |which )?)(specifies|represents?|defines?|describes?|is used to create|contains?|is|allows you to create|manages?|provisions?|for)\b| (that|which)\b)?[.:]?\s*`),
		regexp.MustCompile(`(?i)^(the )?((resource )?(type )?)(definition|schema) (for|of) `),
		regexp.MustCompile(`(?i)^(an? |the )?((api )?(response|request|payload|body|envelope|wrapper|message|top-level wrapper)( (object|payload|body|message|envelope|properties|schema|type|data))?) (containing|that (contains|includes|creates)|which (contains|includes)|for|with|to|of|including|includes|contains|from)( (create|creating|update|updating|get|getting|retrieve|retrieving|create or update|creating or updating|adding|add|a (get|create|read) (request|operation)( for)?))? `),
		regexp.MustCompile(`(?i)^(an? |the )?(object|resource|type|message|entity|structure|class|model|definition|schema|json object|properties|details|information|info|configuration object|data)( (that|which))? (representing|represents|describing|describes|defining|defines|containing|contains|holding|holds|about|of|for|specifying|specifies)( the (details|properties|definition|configuration|information) (of|for|about))? `),
		regexp.MustCompile(`(?i)^(this (resource|type|message|object|class|structure|schema) )?(represents?|describes?|specifies|defines?|represents? the resource for|is used to (represent|create)|(contains?|holds?|provides?) (information|details) (about|on|for)) `),
		regexp.MustCompile(`(?i)^(an? )?instance of (an? )?`),
		regexp.MustCompile(`(?i)^(description for|(response|request) schema when interacting with|returns (the |one |an? )?|(this is )?an? (aws )?cloudformation resource (for|that)( (activating|creates|manages))?|\w+ is used to (create|update) (an? )?(new )?|[,;:-]+) ?`),
		regexp.MustCompile(`(?i)^(the )?(details|properties|definition|description|information) (of|for|about) `),
		regexp.MustCompile(`(?i)^parameters (to|for|that) (create|creat(e|ing) (and|or) updat(e|ing)|creating|define|describe)( and update| or update)? `),
	}
	creates = regexp.MustCompile(`(?i)^(description for )?(synchronously |asynchronously |(use this (api|endpoint|operation|call|method) )?to |the (put|create|post) (operation|method) (to )?|(the|an?) (long-running )?(operation|request) to |this (operation|api|endpoint|method) |operation to |api to )?(creates?|adds?|provisions?|inserts?|registers?|puts?|make|set ?up|deploy|define|post|specif(y|ies)|creating)(, ?| ?/ ?| and | or |\(s\) or )?((or )?(creates?|updates?|replaces?|edits?|modif(y|ies)|overwrites?|upserts?|patch(es)?|adds?|deploys?|registers?)(, ?| or |/)?)*( (to|within) an?)? +`)
	// whereAndHow is the end of what a request does.
	whereAndHow = regexp.MustCompile(`(?i)(,? (or|and|else) (updates?|replaces?|modif(y|ies)|overwrites?|updating) (the |an? )?(existing|exiting|one|it|its|that)\b.*| (in|for|under|within|on|to|of|from|by|at|with|using|based on) (the |an? |your )?(specified|given|provided|supplied|parameters?|authenticated|current|data|request|properties|following|calling|caller)\b.*| if (it|one|none|the)\b.*|, and returns? .*| and returns? .*| using the .*| along with .*| in list or get operations|,? (send|by sending) an? (post|put|patch) request.*| using a single http.*| in the (project|subscription|account|organization|resource group|region)\b.*)\.?$`)
)

// aboutThing takes off the beginning that every thing of a spec has.
func aboutThing(text string) string {
	for again := true; again; {
		again = false
		for _, e := range empties {
			if at := e.FindStringIndex(text); at != nil && at[1] > 0 && at[1] < len(text) {
				text, again = text[at[1]:], true
			} else if at != nil && at[1] == len(text) {
				return ""
			}
		}
	}
	if at := creates.FindString(text); at != "" {
		all := split(text)
		return strings.TrimSpace(aboutCreate(all[0]) + " " + strings.Join(all[1:], " "))
	}
	return text
}

// aboutCreate is what is made, and not that it is: "Creates a new ring" is a ring.
func aboutCreate(text string) string {
	all := split(text)
	if len(all) == 0 {
		return ""
	}
	first := all[0]
	if at := creates.FindStringIndex(first); at != nil && at[1] < len(first) {
		first = whereAndHow.ReplaceAllString(first[at[1]:], "")
		first = newOnes.ReplaceAllString(first, "$1 ")
		if first = strings.TrimRight(first, " .,"); first == "" || leftOver.MatchString(first) {
			return ""
		}
		first = upper(withArticle(first)) + "."
	} else if request.MatchString(first) {
		return ""
	}
	if len(all) > 1 && its.MatchString(all[1]) && !request.MatchString(all[1]) {
		first += " " + all[1]
	}
	return first
}

var (
	newOnes   = regexp.MustCompile(`(?i)^(an?|the|one or more)? ?(new|specified|given|single) `)
	leftOver  = regexp.MustCompile(`(?i)^(and|or|to|in|for|with|as|operation|item)\b`)
	anArticle = regexp.MustCompile(`(?i)^an? `)
)

// withArticle has the right one of a and an, if it has one.
func withArticle(s string) string {
	s = strings.TrimSpace(s)
	if at := anArticle.FindString(s); at != "" {
		return article(s[len(at):])
	}
	return s
}

// wordsOf are the words of s in small letters without a plural s. aLongName is three.
func wordsOf(s string) map[string]bool {
	out := map[string]bool{}
	for _, w := range strings.FieldsFunc(s, func(r rune) bool { return !unicode.IsLetter(r) && !unicode.IsDigit(r) }) {
		for _, part := range parts(w) {
			out[singular(strings.ToLower(part))] = true
		}
	}
	return out
}

func parts(w string) []string {
	if strings.Contains(w, " ") { // written for people already, such as Reserved IPs
		return []string{w}
	}
	var out []string
	from := 0
	r := []rune(w)
	for i := 1; i < len(r); i++ {
		if unicode.IsUpper(r[i]) && (unicode.IsLower(r[i-1]) || i+1 < len(r) && unicode.IsLower(r[i+1]) && unicode.IsUpper(r[i-1])) {
			out, from = append(out, string(r[from:i])), i
		}
	}
	return append(out, string(r[from:]))
}

func singular(w string) string {
	switch {
	case len(w) > 4 && strings.HasSuffix(w, "ies"):
		return w[:len(w)-3] + "y"
	case len(w) > 3 && strings.HasSuffix(w, "s") && !strings.HasSuffix(w, "ss") && !strings.HasSuffix(w, "us"):
		return w[:len(w)-1]
	}
	return w
}

// empty are words that are in the texts of every spec and say nothing about a thing.
var empty = func() map[string]bool {
	out := map[string]bool{}
	for _, w := range strings.Fields(`a an the this that these those it its is are was be been being has have had do does can could may might
		must should will would of in on at to for from by with without within into onto as or and not no if when where which who whose whom
		any all each every some one two single multiple many more most other another same such own first new existing given specified
		specific particular particularly certain current associated related corresponding available via per about under over between
		you your we our their them they he she i us me
		resource type object entity item instance thing element record definition detail description property properties propertie parameter
		information info data metadata model schema response request body payload message envelope wrapper class structure set up configuration config setting
		contain contains containing represent represents representing describe describes describing define defines defining defined specify
		specifies specifying hold holds include includes including create creates creating created add adds update updates updating updated
		put get use used uses using make provide provides provided manage manages managing managed allow allows name named id identifier
		version api cloud service account project subscription organization customer user tenant rest crud operation endpoint method call arm
		azure microsoft google gcp aws amazon cloudflare datadog digitalocean github kubernetes k8s vertex
		top level proxy tracked manager contract cloudformation list valid extension base full simple common`) {
		out[singular(w)] = true
	}
	return out
}()
