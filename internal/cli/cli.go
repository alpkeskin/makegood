// Package cli is the makegood command.
package cli

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net/url"
	"runtime/debug"
	"slices"
	"strings"

	"github.com/alpkeskin/makegood/internal/store"
)

const usage = `makegood finishes what AI agents start, or undoes it.

See it work
  makegood demo                    crash in the middle of a refund, and recover

Run it
  makegood init [DIRECTORY]        create a configuration with an example catalog
  makegood validate                check the configuration and the catalog
  makegood serve                   start the server
  makegood import NAME --url URL [--bearer env:VARIABLE]
  makegood import NAME [--env NAME=env:VARIABLE,...] -- PROGRAM [ARGUMENT...]
                                   write a draft catalog for the tools of an
                                   MCP server, to review and complete

Look inside
  makegood preview OPERATION [--input JSON] [--as CLIENT]
                                   show what would be sent and what stands in
                                   the way, without sending or saving anything
  makegood list [--state STATE] [--limit N]
  makegood show TRANSACTION
  makegood events TRANSACTION
  makegood sweep                   compare makegood's records with the services
                                   now, and show the differences that are open

Decide
  makegood approve TRANSACTION OPERATION
  makegood reject TRANSACTION OPERATION [--reason TEXT]
  makegood retry TRANSACTION OPERATION
  makegood resolve TRANSACTION OPERATION OUTCOME [--output JSON]
                                   OUTCOME is what you found out: applied,
                                   not_applied, compensated or kept
  makegood commit TRANSACTION [--accept-failed OPERATION,...]
  makegood compensate TRANSACTION
  makegood pause TRANSACTION
  makegood resume TRANSACTION
  makegood stop NAME [--reason TEXT]
  makegood stop --all              stop a client, or all of them, from starting
                                   work; what is being undone goes on
  makegood start NAME
  makegood start --all             lift a stop

People who sign in to the web page
  makegood user list
  makegood user add NAME [--role ROLE] [--operations PATTERN,...]
  makegood user set NAME [--role ROLE] [--operations PATTERN,...]
                                   ROLE is viewer (default), approver or admin.
                                   An approver with --operations decides only
                                   about those, such as 'payment.*'; all means
                                   every operation
  makegood user password NAME      replace a forgotten password
  makegood user disable NAME
  makegood user enable NAME

Every command takes --config FILE (default makegood.yaml). Commands that show
something take --json. Looking and deciding need a running server, and act as the
first operator whose token can be read, or as --client NAME.
`

// Version is set when a release is built.
var Version string

func version() string {
	if Version != "" {
		return Version
	}
	if info, ok := debug.ReadBuildInfo(); ok && info.Main.Version != "" {
		return info.Main.Version
	}
	return "(devel)"
}

// wrongUse is an error in how the command was typed.
type wrongUse struct{ error }

// Run executes one command and returns the exit code: 0 when it worked, 1 when
// it failed, 2 when it was typed wrong.
func Run(ctx context.Context, args []string, out, errOut io.Writer) int {
	if len(args) == 0 {
		fmt.Fprint(errOut, usage)
		return 2
	}
	err := command(ctx, args[0], args[1:], out, errOut)
	var wrong wrongUse
	switch {
	case err == nil:
		return 0
	case errors.As(err, &wrong):
		fmt.Fprintf(errOut, "makegood: %v\nSee: makegood help\n", err)
		return 2
	}
	fmt.Fprintf(errOut, "makegood: %v\n", err)
	return 1
}

func command(ctx context.Context, name string, args []string, out, errOut io.Writer) error {
	fs := flag.NewFlagSet(name, flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	cfgPath := fs.String("config", "makegood.yaml", "")
	asJSON := fs.Bool("json", false, "")
	as := fs.String("client", "", "")
	state, limit, reason, output, accept, apiOnly := new(string), new(int), new(string), new(string), new(string), new(bool)
	role, operations := new(string), new(string)
	input, asClient := new(string), new(string)
	all := new(bool)

	address, bearer, env := new(string), new(string), new(string)
	var program []string // what follows --, only for import

	var want []string // names of the arguments
	switch name {
	case "help", "-h", "--help":
		fmt.Fprint(out, usage)
		return nil
	case "version", "--version":
		fmt.Fprintln(out, version())
		return nil
	case "init":
		want = []string{"[DIRECTORY]"}
	case "validate", "serve":
	case "import":
		want = []string{"NAME"}
		address, bearer, env = fs.String("url", "", ""), fs.String("bearer", "", ""), fs.String("env", "", "")
		if i := slices.Index(args, "--"); i >= 0 {
			args, program = args[:i], args[i+1:]
		}
	case "demo":
		apiOnly = fs.Bool("api", false, "")
	case "list":
		state, limit = fs.String("state", "", ""), fs.Int("limit", 20, "")
	case "sweep":
	case "preview":
		want = []string{"OPERATION"}
		input, asClient = fs.String("input", "{}", ""), fs.String("as", "", "")
	case "show", "events", "compensate", "pause", "resume":
		want = []string{"TRANSACTION"}
	case "commit":
		want = []string{"TRANSACTION"}
		accept = fs.String("accept-failed", "", "")
	case "approve", "retry":
		want = []string{"TRANSACTION", "OPERATION"}
	case "user":
		want = []string{"ACTION", "NAME"}
		role, operations = fs.String("role", "", ""), fs.String("operations", "", "")
	case "stop", "start":
		want = []string{"[NAME]"}
		all = fs.Bool("all", false, "")
		if name == "stop" {
			reason = fs.String("reason", "", "")
		}
	case "reject":
		want = []string{"TRANSACTION", "OPERATION"}
		reason = fs.String("reason", "", "")
	case "resolve":
		want = []string{"TRANSACTION", "OPERATION", "OUTCOME"}
		output = fs.String("output", "", "")
	default:
		return wrongUse{fmt.Errorf("there is no command %q", name)}
	}

	// The flag package stops at the first argument; allow flags after it too.
	var given []string
	for rest := args; ; {
		if err := fs.Parse(rest); errors.Is(err, flag.ErrHelp) {
			fmt.Fprint(out, usage)
			return nil
		} else if err != nil {
			return wrongUse{err}
		}
		if rest = fs.Args(); len(rest) == 0 {
			break
		}
		given, rest = append(given, rest[0]), rest[1:]
	}
	optional := len(want) == 1 && strings.HasPrefix(want[0], "[")
	if name == "user" && len(given) > 0 && given[0] == "list" {
		want = want[:1]
	}
	if len(given) > len(want) || len(given) < len(want) && !optional {
		return wrongUse{fmt.Errorf("usage: makegood %s", strings.Join(append([]string{name}, want...), " "))}
	}

	if (name == "stop" || name == "start") && (len(given) == 1) == *all {
		return wrongUse{fmt.Errorf("usage: makegood %s NAME, or makegood %s --all", name, name)}
	}

	switch name {
	case "init":
		return initDir(append(given, ".")[0], out)
	case "validate":
		return validate(*cfgPath, out)
	case "serve":
		return serve(ctx, *cfgPath, errOut)
	case "import":
		return importTools(ctx, given[0], *address, *bearer, *env, program, out, errOut)
	case "demo":
		return demo(ctx, *apiOnly, out)
	}

	cfg, err := loadConfig(*cfgPath)
	if err != nil {
		return err
	}
	var r remote
	var who string
	if r.url, who, r.token, err = cfg.operator(*as); err != nil {
		return err
	}
	switch name {
	case "list":
		return r.list(out, *state, *limit, *asJSON)
	case "sweep":
		return r.sweep(out, *asJSON)
	case "preview":
		if !json.Valid([]byte(*input)) {
			return wrongUse{errors.New("--input must be JSON, such as '{\"id\":\"re_1\"}'")}
		}
		return r.preview(out, given[0], *input, *asClient, *asJSON)
	case "show":
		return r.show(out, given[0], *asJSON)
	case "events":
		return r.events(out, given[0], *asJSON)
	case "user":
		return r.user(out, given, *role, *operations, *asJSON)
	case "stop", "start":
		client := store.Everyone
		if !*all {
			client = given[0]
		}
		fmt.Fprintf(errOut, "acting as %s\n", who)
		if name == "stop" {
			return r.stop(out, client, *reason)
		}
		return r.start(out, client)
	}
	body := map[string]any{}
	if len(want) == 1 {
		if *accept != "" {
			body["accept_failed"] = strings.Split(*accept, ",")
		}
		fmt.Fprintf(errOut, "acting as %s\n", who)
		return r.act(out, txPath(given[0])+"/"+name, body, *asJSON)
	}
	switch name {
	case "reject":
		body["reason"] = *reason
	case "resolve":
		body["outcome"] = given[2]
		if *output != "" {
			if !json.Valid([]byte(*output)) {
				return wrongUse{errors.New("--output must be JSON, such as '{\"id\":\"re_1\"}'")}
			}
			body["output"] = json.RawMessage(*output)
		}
	}
	fmt.Fprintf(errOut, "acting as %s\n", who)
	return r.act(out, txPath(given[0])+"/operations/"+url.PathEscape(given[1])+"/"+name, body, *asJSON)
}
