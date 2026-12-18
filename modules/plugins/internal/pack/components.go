package pack

import (
	"encoding/json"
	"net"
	"net/url"
	"path"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/MarioJames/nuevos/server"
)

// reader builds one plugin from the files below its root.
type reader struct {
	files  Files
	plugin Plugin

	declared map[string]Value

	defaults    map[string]string // from ${KEY:-default} of accepted servers
	serversSeen map[string]bool
	skillNames  map[string]bool
	agentNames  map[string]bool
}

func newReader(files Files) *reader {
	return &reader{
		files: files,
		plugin: Plugin{
			Skills: []Skill{}, Servers: []Server{}, Agents: []Agent{},
			Values: []Value{}, Skipped: []Skipped{},
		},
		declared: map[string]Value{},
		defaults: map[string]string{}, serversSeen: map[string]bool{},
		skillNames: map[string]bool{}, agentNames: map[string]bool{},
	}
}

func (r *reader) skip(what, name, why string) {
	r.plugin.Skipped = append(r.plugin.Skipped, Skipped{What: what, Name: name, Why: why})
}

func (r *reader) paths() []string {
	out := make([]string, 0, len(r.files))
	for p := range r.files {
		out = append(out, p)
	}
	slices.Sort(out)
	return out
}

func dirOf(p string) string {
	d := path.Dir(p)
	if d == "." {
		return ""
	}
	return d
}

func joinPath(dir, name string) string {
	if dir == "" {
		return name
	}
	return dir + "/" + name
}

// skillsIn lists the SKILL.md files of a folder: the folder itself when
// includeDirect, and the folders below it (at any depth when recursive).
func (r *reader) skillsIn(container string, recursive, includeDirect bool) []string {
	if includeDirect {
		if container != "" && path.Base(container) == "SKILL.md" {
			if _, ok := r.files[container]; ok {
				return []string{container}
			}
		}
		if _, ok := r.files[joinPath(container, "SKILL.md")]; ok {
			return []string{joinPath(container, "SKILL.md")}
		}
	}
	var out []string
	prefix := ""
	if container != "" {
		prefix = container + "/"
	}
	for _, p := range r.paths() {
		if !strings.HasPrefix(p, prefix) || path.Base(p) != "SKILL.md" {
			continue
		}
		rel := strings.TrimPrefix(p, prefix)
		if recursive {
			if strings.Contains(rel, "/") {
				out = append(out, p)
			}
		} else if strings.Count(rel, "/") == 1 {
			out = append(out, p)
		}
	}
	return out
}

func (r *reader) mdFilesIn(dir string, recursive bool) []string {
	var out []string
	prefix := ""
	if dir != "" {
		prefix = dir + "/"
	}
	for _, p := range r.paths() {
		if !strings.HasPrefix(p, prefix) || !strings.HasSuffix(strings.ToLower(p), ".md") {
			continue
		}
		if !recursive && strings.Contains(strings.TrimPrefix(p, prefix), "/") {
			continue
		}
		out = append(out, p)
	}
	return out
}

func (r *reader) addSkills(paths []string, command bool) {
	slices.Sort(paths)
	for _, p := range paths {
		r.addSkill(p, command)
	}
}

func (r *reader) addSkill(p string, command bool) {
	fm, body, hasFM, err := parseMarkdown(r.files[p])
	name := fm.Name
	if name == "" {
		if command {
			name = strings.TrimSuffix(path.Base(p), path.Ext(p))
		} else if d := dirOf(p); d != "" {
			name = path.Base(d)
		} else {
			name = "skill"
		}
	}
	invalid := func() { r.skip("skill", name, "invalid") }
	if err != nil {
		invalid()
		return
	}
	description := fm.Description
	if command {
		if !looseNameRule.MatchString(name) {
			invalid()
			return
		}
		if description == "" {
			description = firstLine(body)
		}
	} else {
		if !hasFM || !skillNameRule.MatchString(name) || description == "" ||
			utf8.RuneCountInString(description) > 1024 {
			invalid()
			return
		}
	}
	if description == "" {
		invalid()
		return
	}
	if r.skillNames[name] {
		invalid()
		return
	}
	r.skillNames[name] = true
	r.plugin.Skills = append(r.plugin.Skills, Skill{Name: name, Description: description, Path: p})
}

func (r *reader) addAgents(paths []string) {
	slices.Sort(paths)
	for _, p := range paths {
		fm, body, _, err := parseMarkdown(r.files[p])
		name := fm.Name
		if name == "" {
			name = strings.TrimSuffix(path.Base(p), path.Ext(p))
		}
		if err != nil || !looseNameRule.MatchString(name) || fm.Description == "" || body == "" ||
			r.agentNames[name] {
			r.skip("agent", name, "invalid")
			continue
		}
		r.agentNames[name] = true
		r.plugin.Agents = append(r.plugin.Agents, Agent{Name: name, Description: fm.Description, Path: p})
	}
}

// --- servers ---

var (
	placeholderRule = regexp.MustCompile(`\$\{([^}]*)\}`)
	rootPlaceholder = regexp.MustCompile(`\$\{(CLAUDE_PLUGIN_ROOT|PLUGIN_ROOT|PLUGIN_DATA)(?::[^}]*)?\}`)
	valueKeyRule    = regexp.MustCompile(`^[A-Za-z0-9_][A-Za-z0-9_.-]*$`)
	headerNameRule  = regexp.MustCompile("^[!#$%&'*+\\-.^_`|~0-9A-Za-z]+$")
	schemeRule      = regexp.MustCompile(`^[a-z][a-z0-9+.-]*$`)
)

type placeholderUse struct {
	keys     map[string]bool
	defaults map[string]string
}

func (u *placeholderUse) convert(s string) string {
	return placeholderRule.ReplaceAllStringFunc(s, func(m string) string {
		inner := placeholderRule.FindStringSubmatch(m)[1]
		keyPart, def, hasDef := inner, "", false
		if i := strings.Index(inner, ":-"); i >= 0 {
			keyPart, def, hasDef = inner[:i], inner[i+2:], true
		}
		key := strings.TrimPrefix(keyPart, "user_config.")
		if !valueKeyRule.MatchString(key) {
			return m
		}
		u.keys[key] = true
		if hasDef {
			if _, ok := u.defaults[key]; !ok {
				u.defaults[key] = def
			}
		}
		return "${" + key + "}"
	})
}

func (r *reader) addServers(entries map[string]any, strict bool) {
	names := make([]string, 0, len(entries))
	for name := range entries {
		names = append(names, name)
	}
	slices.Sort(names)
	for _, name := range names {
		r.addServer(name, entries[name], strict)
	}
}

func (r *reader) addServer(name string, raw any, strict bool) {
	invalid := func() { r.skip("server", name, "invalid") }
	if name == "" || r.serversSeen[name] {
		invalid()
		return
	}
	entry, ok := raw.(map[string]any)
	if !ok {
		invalid()
		return
	}
	typ := ""
	if v, present := entry["type"]; present {
		s, isStr := v.(string)
		if !isStr {
			invalid()
			return
		}
		typ = s
	}
	switch typ {
	case "", "streamable-http", "http", "sse", "stdio":
	default:
		r.skip("server", name, "unsupported")
		return
	}
	if strict {
		allowed := map[string]bool{"type": true, "url": true, "headers": true, "extensions": true}
		if typ == "stdio" {
			allowed = map[string]bool{"type": true, "command": true, "args": true, "env": true, "cwd": true, "extensions": true}
		}
		for key := range entry {
			if !allowed[key] {
				invalid()
				return
			}
		}
		if v, present := entry["extensions"]; present {
			if _, isObj := v.(map[string]any); !isObj {
				invalid()
				return
			}
		}
	}
	token, tokenOK := serverToken(entry)
	if !tokenOK {
		invalid()
		return
	}
	if typ == "stdio" {
		r.skip("server", name, "local")
		return
	}
	rawURL, hasURL := entry["url"]
	urlText := ""
	if hasURL {
		s, isStr := rawURL.(string)
		if !isStr {
			invalid()
			return
		}
		urlText = s
	}
	if strings.TrimSpace(urlText) == "" {
		r.skip("server", name, "local")
		return
	}
	headers := map[string]string{}
	if v, present := entry["headers"]; present {
		hmap, isObj := v.(map[string]any)
		if !isObj {
			invalid()
			return
		}
		seen := map[string]bool{}
		for hname, hval := range hmap {
			hstr, isStr := hval.(string)
			lower := strings.ToLower(hname)
			if !isStr || !headerNameRule.MatchString(hname) || seen[lower] ||
				strings.ContainsAny(hstr, "\r\n") || controlRunes(hstr) {
				invalid()
				return
			}
			seen[lower] = true
			headers[hname] = hstr
		}
	}
	if rootPlaceholder.MatchString(urlText) {
		r.skip("server", name, "unsupported")
		return
	}
	for _, hval := range headers {
		if rootPlaceholder.MatchString(hval) {
			r.skip("server", name, "unsupported")
			return
		}
	}
	use := &placeholderUse{keys: map[string]bool{}, defaults: map[string]string{}}
	convertedURL := use.convert(urlText)
	convertedHeaders := make(map[string]string, len(headers))
	for _, hname := range sortedKeys(headers) {
		convertedHeaders[hname] = use.convert(headers[hname])
	}
	if !serverURLValid(convertedURL, r.declared, use.defaults) {
		invalid()
		return
	}
	keys := make([]string, 0, len(use.keys))
	for k := range use.keys {
		keys = append(keys, k)
	}
	slices.Sort(keys)
	for k, def := range use.defaults {
		if _, ok := r.defaults[k]; !ok {
			r.defaults[k] = def
		}
	}
	r.serversSeen[name] = true
	r.plugin.Servers = append(r.plugin.Servers, Server{
		Name: name, URL: convertedURL, SSE: typ == "sse",
		Headers: convertedHeaders, Values: keys, Token: token,
	})
}

// serverToken reads "token" of our extension in a server entry. A token
// that is there but is not a boolean makes the server invalid.
func serverToken(entry map[string]any) (bool, bool) {
	ext, ok := entry["extensions"].(map[string]any)
	if !ok {
		return false, true
	}
	ns, ok := ext[Extension].(map[string]any)
	if !ok {
		return false, true
	}
	v, present := ns["token"]
	if !present {
		return false, true
	}
	b, isBool := v.(bool)
	return b, isBool
}

func controlRunes(s string) bool {
	return strings.ContainsFunc(s, func(c rune) bool { return unicode.IsControl(c) && c != '\t' })
}

func sortedKeys(m map[string]string) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	slices.Sort(out)
	return out
}

// serverURLValid checks a converted server URL: https, or http to localhost
// or an IP host; no user information or fragment. A placeholder in the host
// needs a declaration or a default.
func serverURLValid(u string, declared map[string]Value, defaults map[string]string) bool {
	if strings.ContainsFunc(u, func(c rune) bool { return unicode.IsSpace(c) || unicode.IsControl(c) }) ||
		strings.Contains(u, "#") {
		return false
	}
	i := strings.Index(u, "://")
	if i < 0 {
		return false
	}
	scheme := strings.ToLower(u[:i])
	if !schemeRule.MatchString(scheme) {
		return false
	}
	rest := u[i+3:]
	authEnd := len(rest)
	if j := strings.IndexAny(rest, "/?"); j >= 0 {
		authEnd = j
	}
	authority := rest[:authEnd]
	if strings.Contains(placeholderRule.ReplaceAllString(authority, ""), "@") {
		return false
	}
	hostRaw, portRaw := splitHostPort(authority)
	hostKeys := placeholderKeys(hostRaw)
	literalHost := strings.Trim(placeholderRule.ReplaceAllString(hostRaw, ""), "[]")
	if literalHost == "" && len(hostKeys) == 0 {
		return false
	}
	for _, k := range hostKeys {
		if _, hasDecl := declared[k]; !hasDecl {
			if _, hasDef := defaults[k]; !hasDef {
				return false
			}
		}
	}
	switch scheme {
	case "https":
	case "http":
		if strings.EqualFold(literalHost, "localhost") || net.ParseIP(literalHost) != nil {
			break
		}
		if len(hostKeys) == 0 {
			return false
		}
	default:
		return false
	}
	portPart := ""
	if portRaw != nil {
		portPart = ":" + placeholderRule.ReplaceAllStringFunc(*portRaw, func(string) string { return "0" })
	}
	candidate := u[:i+3] + placeholderRule.ReplaceAllStringFunc(hostRaw, func(string) string { return "host" }) +
		portPart + placeholderRule.ReplaceAllString(rest[authEnd:], "x")
	parsed, err := url.Parse(candidate)
	if err != nil || parsed.User != nil || parsed.Host == "" {
		return false
	}
	return true
}

func placeholderKeys(s string) []string {
	var out []string
	for _, m := range placeholderRule.FindAllStringSubmatch(s, -1) {
		out = append(out, m[1])
	}
	return out
}

// splitHostPort cuts an authority at the port colon outside any placeholder.
func splitHostPort(authority string) (string, *string) {
	if strings.HasPrefix(authority, "[") {
		if j := strings.Index(authority, "]"); j >= 0 {
			host := authority[:j+1]
			if rest := authority[j+1:]; strings.HasPrefix(rest, ":") {
				p := rest[1:]
				return host, &p
			}
			return host, nil
		}
	}
	depth := 0
	for i := 0; i < len(authority); i++ {
		switch {
		case authority[i] == '$' && i+1 < len(authority) && authority[i+1] == '{':
			depth++
			i++
		case authority[i] == '}' && depth > 0:
			depth--
		case authority[i] == ':' && depth == 0:
			p := authority[i+1:]
			return authority[:i], &p
		}
	}
	return authority, nil
}

// --- values ---

func parseUserConfig(manifest map[string]any, r *reader) {
	raw, ok := manifest["userConfig"].(map[string]any)
	if !ok {
		return
	}
	names := make([]string, 0, len(raw))
	for name := range raw {
		names = append(names, name)
	}
	slices.Sort(names)
	for _, name := range names {
		entry, isObj := raw[name].(map[string]any)
		if !isObj {
			continue
		}
		title, _ := entry["title"].(string)
		title = strings.TrimSpace(title)
		if title == "" {
			title = name
		}
		description, _ := entry["description"].(string)
		def := ""
		switch v := entry["default"].(type) {
		case string:
			def = v
		case bool:
			def = strconv.FormatBool(v)
		case json.Number:
			def = v.String()
		case float64:
			def = strconv.FormatFloat(v, 'g', -1, 64)
		}
		secret, _ := entry["sensitive"].(bool)
		if s2, _ := entry["secret"].(bool); s2 {
			secret = true
		}
		required, _ := entry["required"].(bool)
		r.declared[name] = Value{Key: name, Title: title, Description: description, Default: def, Secret: secret, Required: required}
	}
}

func (r *reader) finishValues() {
	used := map[string]bool{}
	for _, s := range r.plugin.Servers {
		for _, k := range s.Values {
			used[k] = true
		}
	}
	keys := make([]string, 0, len(used))
	for k := range used {
		keys = append(keys, k)
	}
	slices.Sort(keys)
	r.plugin.Values = []Value{}
	for _, k := range keys {
		if decl, ok := r.declared[k]; ok {
			v := decl
			if v.Default == "" {
				if def, has := r.defaults[k]; has {
					v.Default = def
				}
			}
			r.plugin.Values = append(r.plugin.Values, v)
			continue
		}
		r.plugin.Values = append(r.plugin.Values, Value{
			Key: k, Title: k, Default: r.defaults[k], Secret: true, Required: true,
		})
	}
}

func (r *reader) finish() Plugin {
	slices.SortFunc(r.plugin.Skills, func(a, b Skill) int {
		if a.Name != b.Name {
			return strings.Compare(a.Name, b.Name)
		}
		return strings.Compare(a.Path, b.Path)
	})
	slices.SortFunc(r.plugin.Agents, func(a, b Agent) int {
		if a.Name != b.Name {
			return strings.Compare(a.Name, b.Name)
		}
		return strings.Compare(a.Path, b.Path)
	})
	slices.SortFunc(r.plugin.Servers, func(a, b Server) int { return strings.Compare(a.Name, b.Name) })
	r.finishValues()
	if r.plugin.Skills == nil {
		r.plugin.Skills = []Skill{}
	}
	if r.plugin.Servers == nil {
		r.plugin.Servers = []Server{}
	}
	if r.plugin.Agents == nil {
		r.plugin.Agents = []Agent{}
	}
	if r.plugin.Values == nil {
		r.plugin.Values = []Value{}
	}
	if r.plugin.Skipped == nil {
		r.plugin.Skipped = []Skipped{}
	}
	return r.plugin
}

// --- app ---

var (
	iconRule           = regexp.MustCompile(`^[A-Z][A-Za-z0-9]{0,40}$`)
	permissionNameRule = regexp.MustCompile(`^[a-zA-Z][a-zA-Z0-9-]{0,31}$`)
)

// nuevosExtension returns our part of "extensions" in a manifest.
func nuevosExtension(manifest map[string]any) (map[string]any, bool) {
	extensions, ok := manifest["extensions"].(map[string]any)
	if !ok {
		return nil, false
	}
	ns, ok := extensions[Extension].(map[string]any)
	return ns, ok
}

func (r *reader) addPermissions(manifest map[string]any) {
	ns, ok := nuevosExtension(manifest)
	if !ok {
		return
	}
	raw, present := ns["permissions"]
	if !present || raw == nil {
		return
	}
	grants := server.Grants{}
	data, err := json.Marshal(raw)
	if err != nil || json.Unmarshal(data, &grants) != nil || grants == nil || checkPermissions(grants) {
		r.skip("permissions", "permissions", "invalid")
		return
	}
	r.plugin.Permissions = grants
}

func (r *reader) addApp(manifest map[string]any, pluginName string) {
	ns, ok := nuevosExtension(manifest)
	if !ok {
		return
	}
	raw, present := ns["app"]
	if !present || raw == nil {
		return
	}
	invalid := func() { r.skip("app", "app", "invalid") }
	_ = pluginName
	appObj, ok := raw.(map[string]any)
	if !ok {
		invalid()
		return
	}
	getStr := func(key string) (string, bool) {
		v, present := appObj[key]
		if !present {
			return "", true
		}
		s, isStr := v.(string)
		return s, isStr
	}
	urlText, ok1 := getStr("url")
	icon, ok2 := getStr("icon")
	area, ok3 := getStr("area")
	if !ok1 || !ok2 || !ok3 {
		invalid()
		return
	}
	if icon != "" && !iconRule.MatchString(icon) {
		invalid()
		return
	}
	if area == "" {
		area = "app"
	}
	if area != "app" && area != "settings" {
		invalid()
		return
	}
	if reason := checkAppURL(urlText); reason != "" {
		invalid()
		return
	}
	// Permissions belong to the plugin now. An "app.permissions" is not read;
	// the page is still read as usual.
	_, hasPermissions := appObj["permissions"]
	r.plugin.App = &App{URL: urlText, Icon: icon, Area: area}
	if hasPermissions {
		r.skip("permissions", "app.permissions", "invalid")
	}
}

func checkAppURL(raw string) string {
	if raw == "" {
		return "url is required"
	}
	if strings.ContainsFunc(raw, func(c rune) bool { return unicode.IsSpace(c) || unicode.IsControl(c) }) {
		return "url must not contain spaces or control characters"
	}
	if utf8.RuneCountInString(raw) > 2000 {
		return "url is too long"
	}
	u, err := url.Parse(raw)
	if err != nil || !u.IsAbs() || u.Host == "" || u.Hostname() == "" {
		return "url must be an absolute URL with a host"
	}
	if u.User != nil {
		return "url must not contain user information"
	}
	if u.Fragment != "" || strings.Contains(raw, "#") {
		return "url must not contain a fragment"
	}
	switch scheme := strings.ToLower(u.Scheme); scheme {
	case "https":
		return ""
	case "http":
		if strings.EqualFold(u.Hostname(), "localhost") || u.Hostname() == "127.0.0.1" {
			return ""
		}
		return "http is allowed only for localhost or 127.0.0.1"
	default:
		return "url must use https"
	}
}

func checkPermissions(g server.Grants) bool {
	keys := make([]string, 0, len(g))
	for k := range g {
		keys = append(keys, k)
	}
	slices.Sort(keys)
	for _, perm := range keys {
		name, verb, _ := strings.Cut(perm, ":")
		switch {
		case name == "*":
			return true
		case verb == "manage":
			return true
		case verb != "read" && verb != "write":
			return true
		case name == "access":
			return true
		case name == "plugins":
			return true
		case name == "system":
			return true
		case !permissionNameRule.MatchString(name):
			return true
		case g[perm] == server.Nothing:
			return true
		}
	}
	return false
}

// --- hooks and other unsupported parts ---

func (r *reader) addUnsupported(manifest map[string]any, manifestFields bool) {
	if _, ok := r.files["hooks.json"]; ok {
		r.skip("hooks", "hooks.json", "unsupported")
	}
	hooksDir := false
	for p := range r.files {
		if strings.HasPrefix(p, "hooks/") {
			hooksDir = true
			break
		}
	}
	if hooksDir {
		r.skip("hooks", "hooks", "unsupported")
	}
	if !manifestFields {
		return
	}
	if _, present := manifest["hooks"]; present {
		if _, hasFile := r.files["hooks.json"]; !hasFile && !hooksDir {
			r.skip("hooks", "hooks", "unsupported")
		}
	}
	if raw, present := manifest["lspServers"]; present {
		if obj, isObj := raw.(map[string]any); isObj {
			names := make([]string, 0, len(obj))
			for name := range obj {
				names = append(names, name)
			}
			slices.Sort(names)
			for _, name := range names {
				r.skip("other", name, "unsupported")
			}
		} else {
			r.skip("other", "lspServers", "unsupported")
		}
	}
	if raw, present := manifest["outputStyles"]; present {
		if obj, isObj := raw.(map[string]any); isObj {
			names := make([]string, 0, len(obj))
			for name := range obj {
				names = append(names, name)
			}
			slices.Sort(names)
			for _, name := range names {
				r.skip("other", name, "unsupported")
			}
		} else {
			r.skip("other", "outputStyles", "unsupported")
		}
	}
}
