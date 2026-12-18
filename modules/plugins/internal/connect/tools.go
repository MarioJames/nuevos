package connect

import (
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/MarioJames/nuevos/module"
	"github.com/MarioJames/nuevos/modules/plugins/internal/pack"
	"github.com/MarioJames/nuevos/platform/mcp"
)

const (
	direct    = 30 // more tools than this are offered through three others
	patience  = 8 * time.Second
	freshFor  = time.Hour
	tryAgain  = 10 * time.Minute
	prefix    = "plugins__"
	nameLimit = 64 - len(prefix) // what model providers accept
)

const (
	findTools  = "find_tools"
	useTool    = "use_tool"
	changeTool = "change_with_tool"
)

// offer is one tool of a service, with the name that the model sees.
type offer struct {
	target
	tool   mcp.Tool
	name   string
	status string
}

var notInName = regexp.MustCompile(`[^a-zA-Z0-9_-]`)

func nameOf(plugin, service, tool string) string {
	from := service
	if plugin != service {
		from = plugin + "-" + service
	}
	name := notInName.ReplaceAllString(from+"__"+tool, "-")
	if len(name) > nameLimit {
		sum := sha256.Sum256([]byte(plugin + "/" + service + "/" + tool))
		name = fmt.Sprintf("%s_%x", name[:nameLimit-9], sum[:4])
	}
	return name
}

// offers returns the tools of everything that the person and the grant allow.
// With wait, services that nobody has asked lately are asked first.
func (s *Service) offers(ctx context.Context, scope module.Scope, wait bool) ([]offer, error) {
	plugins, err := s.Plugins(ctx, scope.Tenant)
	if err != nil {
		return nil, err
	}
	plugins = slices.DeleteFunc(slices.Clone(plugins), func(p pack.Installed) bool { return !pack.Granted(scope.Grant, p.Name) })
	have, err := s.rows(ctx, scope.Tenant, scope.Subject)
	if err != nil {
		return nil, err
	}
	var all, ask []target
	for _, p := range plugins {
		for _, v := range p.Servers {
			t := target{who{scope.Tenant, p.Name, v.Name, scope.Subject}, p, v}
			all = append(all, t)
			r, ok := have[t.who]
			age := time.Since(r.CheckedAt)
			if !ok || r.Status == isNew || r.Status == connected && age > freshFor || r.Status == failed && age > tryAgain {
				ask = append(ask, t)
			}
		}
	}
	if wait && len(ask) > 0 {
		limited, cancel := context.WithTimeout(ctx, patience)
		defer cancel()
		var wg sync.WaitGroup
		for _, t := range ask {
			wg.Go(func() { s.refresh(limited, t, have[t.who]) })
		}
		wg.Wait()
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		if have, err = s.rows(ctx, scope.Tenant, scope.Subject); err != nil {
			return nil, err
		}
	}
	var out []offer
	for _, t := range all {
		r := have[t.who]
		for _, tool := range r.Tools {
			name := nameOf(t.who.plugin, t.who.server, tool.Name)
			if !slices.ContainsFunc(out, func(o offer) bool { return o.name == name }) {
				out = append(out, offer{t, tool, name, r.Status})
			}
		}
	}
	return out, nil
}

// refresh asks a service for its tools. One that was connected and does not
// answer right now keeps its tools: the call will tell.
func (s *Service) refresh(ctx context.Context, t target, before row) {
	c, err := s.check(ctx, t)
	if err == nil && c.Status == failed && before.Status == connected {
		_, _ = s.save(context.WithoutCancel(ctx), s.DB, t.who, connected, c.Error, nil)
	}
}

func (s *Service) Tools(ctx context.Context, scope module.Scope) ([]module.Tool, error) {
	all, err := s.offers(ctx, scope, true)
	if err != nil {
		return nil, err
	}
	all = slices.DeleteFunc(all, func(o offer) bool { return o.status != connected })
	if len(all) > direct {
		return few(all), nil
	}
	out := []module.Tool{}
	for _, o := range all {
		out = append(out, module.Tool{Name: o.name, Description: cmp.Or(o.tool.Description, o.tool.Title, o.tool.Name), Parameters: o.tool.Parameters,
			Needs: needs(o.tool), Owned: true, Repeatable: o.tool.Repeatable, Changes: !o.tool.ReadOnly})
	}
	return out, nil
}

// Brief names the services that the person has to connect first. Without it the
// model only sees that their tools are missing, and guesses why. It is asked
// after Tools, so the states are fresh.
func (s *Service) Brief(ctx context.Context, scope module.Scope) (string, error) {
	if scope.Subject == "" { // nobody is there to sign in
		return "", nil
	}
	plugins, err := s.Plugins(ctx, scope.Tenant)
	if err != nil {
		return "", err
	}
	have, err := s.rows(ctx, scope.Tenant, scope.Subject)
	if err != nil {
		return "", err
	}
	var lines []string
	for _, p := range plugins {
		if !pack.Granted(scope.Grant, p.Name) {
			continue
		}
		for _, v := range p.Servers {
			r := have[who{scope.Tenant, p.Name, v.Name, scope.Subject}]
			why := map[string]string{needLogin: "the person has to sign in", needKey: "the person has to enter a key",
				needValue: "the person has to fill in some information", failed: "it does not answer"}[r.Status]
			if why != "" {
				title := strings.Join(strings.Fields(cmp.Or(p.Title, p.Name)), " ")
				lines = append(lines, fmt.Sprintf("- %s, service %s: %s", title, v.Name, why))
			}
		}
	}
	if len(lines) == 0 {
		return "", nil
	}
	return "These services of plugins are not connected, so their tools are missing:\n" + strings.Join(lines, "\n") +
		"\nWhen a task needs one of them, say so and ask the person to connect it on the page of that plugin under Plugins, " +
		"then to start a new conversation. Do not try to reach it in another way.", nil
}

func needs(t mcp.Tool) string {
	if t.ReadOnly {
		return "read"
	}
	return "write"
}

// few offers many tools without writing all of them into every request. Two
// tools make the calls, because a person may want to be asked before changes.
func few(all []offer) []module.Tool {
	var services []string
	for _, o := range all {
		name := o.plugin.Title
		if o.who.server != o.who.plugin {
			name += " (" + o.who.server + ")"
		}
		if !slices.Contains(services, name) {
			services = append(services, name)
		}
	}
	call := json.RawMessage(`{"type":"object","properties":{"name":{"type":"string","description":"Name of the tool as ` + findTools + ` returned it"},"arguments":{"type":"object","description":"The arguments that the tool asks for"}},"required":["name","arguments"]}`)
	return []module.Tool{
		{Name: findTools, Needs: "read", Owned: true, Repeatable: true,
			Description: "Find tools of the connected services: " + strings.Join(services, ", ") + ". Returns names, descriptions and parameters. Search before you say that something is not possible.",
			Parameters:  json.RawMessage(`{"type":"object","properties":{"query":{"type":"string","description":"A few words about what you want to do, in the language of the service, usually English"}},"required":["query"]}`)},
		{Name: useTool, Needs: "read", Owned: true, Description: "Call a tool that changes nothing, after finding it with " + findTools + ".", Parameters: call},
		{Name: changeTool, Needs: "write", Owned: true, Changes: true, Description: "Call a tool with \"changes\": true, after finding it with " + findTools + ".", Parameters: call},
	}
}

func (s *Service) Call(ctx context.Context, scope module.Scope, name, arguments string) (string, error) {
	all, err := s.offers(ctx, scope, false)
	if err != nil {
		return "", err
	}
	if name == findTools {
		return find(all, arguments)
	}
	through := name
	if name == useTool || name == changeTool {
		var in struct {
			Name      string          `json:"name"`
			Arguments json.RawMessage `json:"arguments"`
		}
		if err := json.Unmarshal([]byte(arguments), &in); err != nil {
			return "", errors.New("name and arguments are required")
		}
		name, arguments = strings.TrimPrefix(in.Name, prefix), string(in.Arguments)
	}
	i := slices.IndexFunc(all, func(o offer) bool { return o.name == name })
	if i < 0 {
		return "", fmt.Errorf("there is no tool %q; the service may have been removed or disconnected", name)
	}
	o := all[i]
	if through == useTool && !o.tool.ReadOnly {
		return "", errors.New("this tool changes something: call it with " + changeTool)
	}
	return s.call(ctx, o, arguments)
}

func (s *Service) call(ctx context.Context, o offer, arguments string) (string, error) {
	signIn := fmt.Errorf("the person has to connect %q again: ask them to open 插件 (Plugins) in the menu and choose it there", o.plugin.Title)
	if o.status != connected {
		return "", signIn
	}
	e, missing, err := s.fill(ctx, o.target)
	if err != nil {
		return "", err
	}
	if len(missing) > 0 {
		return "", signIn
	}
	l, err := s.session(o.target, e)
	if err != nil {
		return "", err
	}
	out, err := l.sess.Call(context.WithValue(ctx, writeKey{}, !o.tool.ReadOnly), o.tool.Name, arguments)
	s.release(l)
	if err == nil {
		return out, nil
	}
	if refused := l.http.refused(); refused != nil {
		s.drop(o.who)
		status, problem, err := s.ask(ctx, o.target, e, refused)
		if err == nil {
			_, err = s.save(ctx, s.DB, o.who, status, problem, nil)
		}
		return "", errors.Join(signIn, err)
	}
	return "", errors.New(e.words(err))
}

// find ranks tools by how many of the words they contain. The name counts more.
func find(all []offer, arguments string) (string, error) {
	var in struct {
		Query string `json:"query"`
	}
	if err := json.Unmarshal([]byte(arguments), &in); err != nil || strings.TrimSpace(in.Query) == "" {
		return "", errors.New("query is required")
	}
	type hit struct {
		Name        string          `json:"name"`
		Description string          `json:"description"`
		Parameters  json.RawMessage `json:"parameters,omitempty"`
		Changes     bool            `json:"changes"`
		score       int
	}
	hits := []hit{}
	for _, o := range all {
		if o.status != connected {
			continue
		}
		h := hit{Name: o.name, Description: cmp.Or(o.tool.Description, o.tool.Title), Parameters: o.tool.Parameters, Changes: !o.tool.ReadOnly}
		name, text := strings.ToLower(o.name+" "+o.tool.Title), strings.ToLower(o.tool.Description)
		for word := range strings.FieldsSeq(strings.ToLower(in.Query)) {
			if strings.Contains(name, word) {
				h.score += 2
			} else if strings.Contains(text, word) {
				h.score++
			}
		}
		if h.score > 0 {
			hits = append(hits, h)
		}
	}
	slices.SortStableFunc(hits, func(a, b hit) int { return b.score - a.score })
	if len(hits) == 0 {
		return "No tool matches. Try other words.", nil
	}
	b, err := json.Marshal(hits[:min(10, len(hits))])
	return string(b), err
}
