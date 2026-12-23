package cli

import (
	"fmt"
	"io"
	"net/url"

	"github.com/alpkeskin/makegood/internal/service"
	"github.com/alpkeskin/makegood/internal/store"
)

func clientPath(name string) string { return "/v1/clients/" + url.PathEscape(name) }

func (r remote) stop(out io.Writer, client, reason string) error {
	var res service.Stopped
	if err := r.do("POST", clientPath(client)+"/stop", map[string]string{"reason": reason}, &res); err != nil {
		return err
	}
	name := service.Clean(client)
	if client == store.Everyone {
		name = "all clients"
	}
	if res.InProgress == nil {
		fmt.Fprintf(out, "Stopped %s. The number of calls still in progress is not known.\n", name)
		return nil
	}
	fmt.Fprintf(out, "Stopped %s. Calls still in progress: %d.\n", name, *res.InProgress)
	return nil
}

func (r remote) start(out io.Writer, client string) error {
	if err := r.do("POST", clientPath(client)+"/start", nil, &struct{}{}); err != nil {
		return err
	}
	if client == store.Everyone {
		fmt.Fprintln(out, "Lifted the stop of all clients. Clients stopped by name stay stopped.")
		return nil
	}
	fmt.Fprintf(out, "Started %s.\n", service.Clean(client))
	return nil
}
