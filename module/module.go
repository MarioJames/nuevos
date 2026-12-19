// Package module is the contract between the engine, the server and the modules.
// It holds types only. A module imports this package and never another module.
package module

import (
	"context"
	"encoding/json"
	"errors"
	"io/fs"
	"net/netip"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/MarioJames/nuevos/server"
)

// Manifest is modules/<name>/module.json: what must be known before any code of
// the module runs. The directory is the name, so the file does not repeat it.
type Manifest struct {
	Requires  []string `json:"requires"`  // modules without which this one makes no sense
	Publishes []string `json:"publishes"` // facts, without the module name: "topic_deleted"
	Receives  []string `json:"receives"`  // facts of other modules: "chat.topic_deleted"
}

// Definition is written by cmd/pack from the manifest and the package's Open.
type Definition struct {
	Name string
	Manifest
	Open func(context.Context, Deps) (Parts, error)
}

// Deps is what every module gets. Nothing here is opened by a module itself.
type Deps struct {
	DB      *pgxpool.Pool // shared by all modules
	API     *server.Group // /v1/<name>; callers are known and allowed before a handler runs
	Config  json.RawMessage
	Migrate func(context.Context, fs.FS) error // migrations/*.sql of the module
	Publish Publish                            // a fact, for whoever receives it
	Enqueue Publish                            // work of the module itself, named in Parts.Work
	// Signal tells the open pages of a person that something of this module has
	// changed for them, once tx commits, so that they read it again. It carries
	// no data; pages learn it under the module's name.
	Signal  func(ctx context.Context, tx pgx.Tx, tenant, subject string) error
	Secrets Secrets // the module's own; tenant "" holds those of its section
	Offers  *Offers
	// Networks may be reached although they are not public (platform.allow_networks).
	Networks []netip.Prefix
	// URL is the address under which people reach this deployment (platform.url),
	// without a slash at the end. Empty when it is not set.
	URL string
}

// Secrets keeps keys and passwords encrypted, apart from the tables of the
// module. Names are the module's own, such as "provider/openai". Get one right
// before it is used and do not keep it: then a change counts at once.
type Secrets interface {
	// Put saves in the transaction of the change that the secret belongs to.
	Put(ctx context.Context, tx pgx.Tx, tenant, name string, v server.Secret) error
	Get(ctx context.Context, tenant, name string) (server.Secret, error) // ErrNoSecret
	Delete(ctx context.Context, tx pgx.Tx, tenant, name string) error
}

var ErrNoSecret = errors.New("there is no such secret")

// Parts is what an open module plugs in. Every field may be empty.
type Parts struct {
	Tools Toolset
	Work  map[string]Work // background work, and every fact in the manifest's receives
	Close func()
}

// Work is done in the background. It is tried again after errors and crashes.
type Work struct {
	// Run does the slow part. What it returns is saved in one transaction with
	// the mark that the work is done, so it takes effect exactly once.
	Run    func(context.Context, Task) (Save, error)
	GaveUp func(context.Context, pgx.Tx, Task, error) error // after the last attempt
	// Every starts the work again and again, once for all processes together and
	// not while it is still running. At least five seconds. The task is empty.
	Every    time.Duration
	Timeout  time.Duration // one minute when zero
	Attempts int           // eight when zero
}

type Save func(context.Context, pgx.Tx) error

type Task struct {
	Tenant  string
	Data    json.RawMessage
	Attempt int
}

// Publish records a fact or work in the transaction of the change behind it.
type Publish func(ctx context.Context, tx pgx.Tx, name, tenant string, data any) error

// Offers holds what modules do for each other on request, by interface type.
type Offers struct{ list []any }

func (o *Offers) Add(v any) { o.list = append(o.list, v) }

// Find returns the enabled implementation of an interface from this package.
// Call it when the answer is needed, not in Open: modules open in any order.
func Find[T any](o *Offers) (T, bool) {
	for _, v := range o.list {
		if t, ok := v.(T); ok {
			return t, true
		}
	}
	var none T
	return none, false
}

// Runner starts agents. The engine offers it.
type Runner interface {
	// Start takes the body of POST /v1/runs and begins a run with the rights that
	// the person has now. The same id starts only one run, so it can be repeated.
	// A *server.Error says that it will not work later either.
	Start(ctx context.Context, by server.Identity, id string, request json.RawMessage) error
	// Check finds mistakes in a request that is kept for later. It starts nothing.
	Check(ctx context.Context, by server.Identity, request json.RawMessage) error
	// Delete stops a run and removes it with everything it stored. A run that is
	// gone already is no error, so it can be repeated.
	Delete(ctx context.Context, by server.Identity, id string) error
}

// RunSender delivers a follow-up message to an existing run on behalf of the
// person who owns it. The engine offers it alongside Runner.
type RunSender interface {
	Send(ctx context.Context, by server.Identity, id, message string) error
}

// RunActions lets first-party plugins inspect a stored tool call result and
// execute tools that the run was granted, on behalf of the person who owns it.
// The engine offers it alongside Runner and RunSender.
type RunActions interface {
	// ToolResult returns the server tool name and stored result content of callID
	// in runID, checking runs:read permission and run ownership.
	ToolResult(ctx context.Context, by server.Identity, runID, callID string) (toolName, result string, err error)
	// CallTool invokes one server tool that runID was granted, re-checking the
	// caller's live permissions and run ownership.
	CallTool(ctx context.Context, by server.Identity, runID, toolName, arguments string) (string, error)
}

// Models answers short requests around a run, such as naming a conversation.
// The engine offers it. A call is not a run, but its tokens count in usage
// under the model that answered.
type Models interface {
	// Complete sends one system prompt and one user message to the small model
	// (setting runs.small_model, otherwise the default model) and returns the
	// text of its answer. No tools, no history, no thinking. by says whose call
	// it is, so the tokens count for that tenant and person.
	Complete(ctx context.Context, by server.Identity, system, user string) (string, error)
}

// EngineFacts are the facts that modules can receive from the engine.
var EngineFacts = []string{"runs.status", "runs.usage"}

// RunStatus is the fact "runs.status": a run has a new status, stored in the
// same transaction. Facts can arrive out of order; the higher Seq is the newer.
type RunStatus struct {
	RunID   string `json:"run_id"`
	Subject string `json:"subject"` // whose run it is, empty for a backend
	Status  string `json:"status"`  // running, waiting, completed, failed or cancelled
	Seq     int64  `json:"seq"`
	Error   string `json:"error,omitempty"` // the code, when it failed
	Model   string `json:"model"`
	Agent   string `json:"agent,omitempty"` // as named in the request
	// Tokens that the run has used so far, from its beginning. Cached ones are
	// part of the input.
	InputTokens  int64 `json:"input_tokens"`
	CachedTokens int64 `json:"cached_tokens"`
	OutputTokens int64 `json:"output_tokens"`
}

// ModelUsage is the fact "runs.usage": a model call that is not a run, such
// as naming a conversation, used these tokens. Model is the configured model
// that answered it.
type ModelUsage struct {
	Subject      string `json:"subject"` // whose call it is, empty for a backend
	Model        string `json:"model"`
	InputTokens  int64  `json:"input_tokens"`
	CachedTokens int64  `json:"cached_tokens"`
	OutputTokens int64  `json:"output_tokens"`
}

// Notice tells a person about something that happened without them.
type Notice struct {
	Subject string
	// Key says what it is about, unique for the person and beginning with the
	// name of the module. A new notice replaces the old one with the same key.
	Key   string
	Kind  string // "waiting": it needs the person. "done" or "failed": it is over.
	Title string // what it is about in the person's own words, such as a conversation's title
	Href  string // the page that shows it, such as "/chat/c_1"
}

// Notices passes them on. The module notices offers it. Without that module
// nobody is told, which is no error.
type Notices interface {
	Notify(ctx context.Context, tx pgx.Tx, tenant string, n Notice) error
	// Settle removes a notice that nobody needs any more. None is no error.
	Settle(ctx context.Context, tx pgx.Tx, tenant, subject, key string) error
}

// Agents knows the agents that people set up. The module agents offers it.
type Agents interface {
	// Agent returns what the agent adds to the body of POST /v1/runs: model,
	// system, toolsets. A *server.Error when there is none.
	Agent(ctx context.Context, by server.Identity, id string) (json.RawMessage, error)
}

// ExternalProgram is a coding program that an External can run.
type ExternalProgram struct {
	Name  string `json:"name"`  // as ExternalTurn.Program names it
	Title string `json:"title"` // as people know it, such as "Claude Code"
	// Auth lists how the program can reach a model: AuthSubscription, AuthAPI.
	Auth []string `json:"auth"`
	// Protocols lists the wire formats of nuevos models the program can use
	// with AuthAPI: "anthropic", "chat", "responses". Empty without AuthAPI.
	Protocols []string `json:"protocols"`
	// Asks says that the program asks before it changes something when
	// ExternalTurn.Ask is set. Without it the program follows its own settings.
	Asks bool `json:"asks"`
}

// External runs coding programs (Claude Code, Codex, OpenCode, Antigravity) on
// a person's own devices, one turn of a conversation at a time. The module
// devices offers it; the engine drives a run with it when the agent says so.
type External interface {
	// Programs lists the coding programs this External can run. The list is
	// static and safe to call often.
	Programs() []ExternalProgram
	// Begin starts one turn on the device. The caller chooses id, which makes
	// Begin repeatable: a second Begin with the same id starts nothing. The
	// device must belong to by.Subject, else a *server.Error 404. An offline
	// device is not an error here: the turn's first event then is an error
	// event with the code "offline".
	Begin(ctx context.Context, by server.Identity, id string, turn ExternalTurn) error
	// Events returns the events of turn id with Seq > after, in order. It waits
	// up to wait for at least one and returns none when wait passes or ctx
	// ends. The last event of a finished turn has the type "done" or "error".
	Events(ctx context.Context, by server.Identity, id string, after int64, wait time.Duration) ([]ExternalEvent, error)
	// Decide answers the permission request of turn id. Repeatable; an answer
	// for a finished turn is ignored.
	Decide(ctx context.Context, by server.Identity, id, request string, allow bool) error
	// Cancel stops turn id on the device. Repeatable.
	Cancel(ctx context.Context, by server.Identity, id string) error
}

// How an external turn reaches a model.
const (
	AuthSubscription = "subscription" // the program's own sign-in on the device
	AuthAPI          = "api"          // a model of nuevos, through the relay
)

// ExternalTurn is one message to a program on a device.
type ExternalTurn struct {
	Program string `json:"program"`
	Device  string `json:"device"`
	Dir     string `json:"dir"`               // absolute or starting with ~
	Session string `json:"session,omitempty"` // the program's session to continue; "" starts one
	Message string `json:"message"`
	// Ask: the program asks before it changes anything and waits for Decide.
	// Without it the program runs without asking.
	Ask   bool           `json:"ask"`
	Auth  string         `json:"auth"`
	Relay *ExternalRelay `json:"relay,omitempty"` // with AuthAPI only
}

// ExternalRelay is how a program reaches a model of nuevos. The token works
// until the run settles; the real key of the provider stays on the server.
type ExternalRelay struct {
	// BaseURL is a path such as /v1/runs/relay/anthropic; the device puts the
	// address of the server it is connected to in front of it.
	BaseURL  string `json:"base_url"`
	Token    string `json:"token"`
	Model    string `json:"model"`
	Protocol string `json:"protocol"` // anthropic | chat | responses
}

// Types of ExternalEvent.
const (
	ExternalText       = "text"       // Text: a piece of the answer
	ExternalTool       = "tool"       // ID, Name, Input: the program calls a tool
	ExternalResult     = "result"     // ID, Output, Failed: what the tool returned
	ExternalPermission = "permission" // Request, ID, Name, Input: the program asks before a tool call
	ExternalSession    = "session"    // Session: the program's session, to continue it later
	ExternalDone       = "done"       // Text, tokens: the turn ended; Text is the whole final answer
	ExternalError      = "error"      // Code, Message: the turn ended without an answer
)

// Codes of an ExternalError event.
const (
	ExternalOffline      = "offline"
	ExternalNotInstalled = "not_installed"
	ExternalNotLoggedIn  = "not_logged_in"
	ExternalBadDir       = "bad_dir"
	ExternalCancelled    = "cancelled"
	ExternalFailed       = "failed"
)

// ExternalEvent is one thing that happened in an external turn. The device
// numbers them from 1 without gaps.
type ExternalEvent struct {
	Seq          int64  `json:"seq"`
	Type         string `json:"type"`
	Text         string `json:"text,omitempty"`
	ID           string `json:"id,omitempty"`    // the program's id of the tool call
	Name         string `json:"name,omitempty"`  // the tool as the program names it: Bash, Edit, …
	Input        string `json:"input,omitempty"` // the tool's arguments as JSON text
	Output       string `json:"output,omitempty"`
	Failed       bool   `json:"failed,omitempty"`
	Request      string `json:"request,omitempty"` // answer it with Decide
	Session      string `json:"session,omitempty"`
	Code         string `json:"code,omitempty"`
	Message      string `json:"message,omitempty"` // for the person; the program's own words when it has them
	InputTokens  int64  `json:"input_tokens,omitempty"`
	CachedTokens int64  `json:"cached_tokens,omitempty"`
	OutputTokens int64  `json:"output_tokens,omitempty"`
}

// File belongs to a run: a person sent it, or a tool made it.
type File struct {
	ID   string `json:"id"`
	Name string `json:"name"`
	Type string `json:"type"` // media type
	Size int64  `json:"size"`
}

// MaxFile is the size limit of one file in bytes.
const MaxFile = 20 << 20

// Files keeps the files of runs. The engine offers it. A toolset that makes a
// file returns {"files":[File]} as its result, and the conversation shows it.
type Files interface {
	Put(ctx context.Context, by server.Identity, runID, name, mediaType string, data []byte) (File, error)
	Get(ctx context.Context, by server.Identity, id string) (File, []byte, error)
	// OfRun lists the files that were sent to the run or made in it, oldest first.
	OfRun(ctx context.Context, by server.Identity, runID string) ([]File, error)
}

// Plugins knows the plugins that a workspace has installed and switched on. The
// module plugins offers it.
type Plugins interface {
	// PluginFiles returns the files of the plugins by path, "<plugin>/<file>", so
	// that a sandbox can run the scripts in them. They belong below PluginRoot.
	// grant is Scope.Grants[PluginsToolset] of the run: only the plugins that the
	// run may use are returned.
	PluginFiles(ctx context.Context, tenant string, grant json.RawMessage) (map[string][]byte, error)
	// PluginAgents returns the agents that the plugins bring, ready to use.
	PluginAgents(ctx context.Context, tenant string) ([]PluginAgent, error)
}

// PluginsToolset is the name under which a run is given its plugins. A run
// without it uses no plugin.
const PluginsToolset = "plugins"

// Person is somebody as the sign-in service of the company describes them.
type Person struct {
	Name       string
	Email      string
	Issuer     string // of the sign-in service
	ExternalID string // the person's ID there
}

// People knows who signs in. The module access offers it.
type People interface {
	// Person returns the zero value for somebody who never signed in.
	Person(ctx context.Context, subject string) (Person, error)
}

// PluginRoot is where a sandbox keeps the files of plugins: PluginRoot/<plugin>/…
// The text of a skill names its own folder this way.
const PluginRoot = "/plugins"

// PluginAgent is an agent that comes with a plugin. Nobody can change it.
type PluginAgent struct {
	ID          string // "<plugin>:<name>", used like the ID of any other agent
	Plugin      string // the title of the plugin
	Name        string
	Description string
	System      string // its instructions
}

// Tool is offered to the model as <module>__<name>.
type Tool struct {
	Name        string
	Description string
	Parameters  json.RawMessage
	Needs       string // "read", "write" or "manage"; checked when a run starts and on every call
	Owned       bool   // Call respects Scope.Owner
	Repeatable  bool   // a call that may have run already can be sent again
	// Changes marks a tool that changes something people care about outside of the
	// run. They can ask to be asked first. Work inside a sandbox is not marked.
	Changes bool
}

// Scope tells a toolset for whom it works. Grant is what the run was given when
// it was created, in the toolset's own format.
type Scope struct {
	Tenant  string
	Subject string // the person the run works for, empty for a backend
	Owner   string // see server.Caller
	RunID   string
	CallID  string // stays the same when a call is repeated, so it identifies the work
	Grant   json.RawMessage
	// Grants is what the run was given for every toolset it has, by the name of
	// the toolset. A toolset reads here what another one may use for this run.
	Grants map[string]json.RawMessage
}

// Toolset runs the tools of a module. Names arrive without the module prefix.
type Toolset interface {
	Tools(ctx context.Context, s Scope) ([]Tool, error)
	// Call returns ErrLater when the result will arrive through the run's input.
	Call(ctx context.Context, s Scope, name, arguments string) (string, error)
}

// Briefer is a toolset that has something to tell the model before it starts,
// such as what it remembers about the person. The text is added to the system
// prompt once, when a run is created, and stays the same for the whole run.
// Empty when there is nothing. Needs "<module>:read"; respect Scope.Subject.
type Briefer interface {
	Brief(ctx context.Context, s Scope) (string, error)
}

// ErrLater leaves a call open. The run waits and takes no memory until the result arrives.
var ErrLater = errors.New("the result follows later")
