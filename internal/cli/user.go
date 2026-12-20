package cli

import (
	"fmt"
	"io"
	"net/url"
	"strings"
	"text/tabwriter"

	"github.com/alpkeskin/makegood/internal/service"
)

// user manages the people who sign in to the web page.
func (r remote) user(out io.Writer, args []string, role, operations string, asJSON bool) error {
	action, name := args[0], strings.ToLower(append(args, "")[1])
	path := "/v1/users/" + url.PathEscape(name)
	change := map[string]any{}
	if role != "" {
		change["role"] = role
	}
	switch operations {
	case "":
	case "all":
		change["operations"] = []string{}
	default:
		change["operations"] = strings.Split(operations, ",")
	}
	if len(change) > 0 && action != "add" && action != "set" {
		return wrongUse{fmt.Errorf("user %s takes no --role or --operations", action)}
	}

	var u service.User
	switch action {
	case "list":
		return r.users(out, asJSON)
	case "add", "password":
		var made struct{ Password string }
		if action == "add" {
			path, change["name"] = "/v1/users", name
		} else {
			path += "/password"
		}
		if err := r.do("POST", path, change, &made); err != nil {
			return err
		}
		if asJSON {
			return printJSON(out, map[string]string{"name": name, "password": made.Password})
		}
		fmt.Fprintf(out, "First password of %s: %s\nIt is shown only now, and has to be replaced at %s.\n", name, made.Password, r.url)
		return nil
	case "set":
		if len(change) == 0 {
			return wrongUse{fmt.Errorf("user set needs --role or --operations")}
		}
	case "disable", "enable":
		change["disabled"] = action == "disable"
	default:
		return wrongUse{fmt.Errorf("there is no user %s; use list, add, set, password, disable or enable", action)}
	}
	if err := r.do("PATCH", path, change, &u); err != nil {
		return err
	}
	if asJSON {
		return printJSON(out, u)
	}
	return printUsers(out, []service.User{u})
}

func (r remote) users(out io.Writer, asJSON bool) error {
	var page struct{ Users []service.User }
	if err := r.do("GET", "/v1/users", nil, &page); err != nil {
		return err
	}
	if asJSON {
		return printJSON(out, page.Users)
	}
	if len(page.Users) == 0 {
		fmt.Fprintln(out, "Nobody yet. Add someone with: makegood user add NAME --role admin")
		return nil
	}
	return printUsers(out, page.Users)
}

func printUsers(out io.Writer, users []service.User) error {
	w := tabwriter.NewWriter(out, 0, 0, 2, ' ', 0)
	fmt.Fprintln(w, "NAME\tROLE\tDECIDES ABOUT\tSTATUS\tLAST SIGN-IN")
	for _, u := range users {
		about := map[service.Role]string{service.Viewer: "nothing"}[u.Role]
		if len(u.Operations) > 0 {
			about = strings.Join(u.Operations, ", ")
		} else if about == "" {
			about = "everything"
		}
		status, last := "active", "never"
		if u.Disabled {
			status = "disabled"
		} else if u.MustChange {
			status = "first password"
		}
		if !u.LastSignIn.IsZero() {
			last = stamp(u.LastSignIn)
		}
		fmt.Fprintf(w, "%s\t%s\t%s\t%s\t%s\n", u.Name, u.Role, about, status, last)
	}
	return w.Flush()
}
