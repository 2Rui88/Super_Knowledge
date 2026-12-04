package pybridge

import "context"

// Link is one Python helper, reached over HTTP or as a subprocess.
type Link struct {
	service *Service
	command *Command
}

// Open prepares the way to a package. `exits` maps the exit codes of its command line to the
// error codes its service reports, so both ways fail with the same words.
func Open(pkg string, service Options, local Local, exits map[int]string) (*Link, error) {
	if service.URL == "" {
		return &Link{command: &Command{python: local.Python, dir: local.Dir, pkg: pkg, timeout: service.Timeout,
			grace: local.Grace, exits: exits}}, nil
	}
	remote, err := Dial(service)
	if err != nil {
		return nil, err
	}
	return &Link{service: remote}, nil
}

// Remote reports whether a service takes the calls. A subprocess keeps no state between them.
func (l *Link) Remote() bool { return l.service != nil }

// Do carries one call to the helper and returns its whole reply.
func (l *Link) Do(ctx context.Context, call Call) ([]byte, error) {
	if l.service != nil {
		return l.service.Call(ctx, call.Method, call.Path, call.Body)
	}
	if call.Stdin == nil {
		call.Stdin = call.Body
	}
	return l.command.Run(ctx, call.Stdin, call.Args...)
}

// Check waits for the service and lets `verify` inspect its /info document. A subprocess has
// nothing to wait for: a missing interpreter or dependency shows at the first call.
func (l *Link) Check(ctx context.Context, verify func(info []byte) error) error {
	if l.service == nil {
		return nil
	}
	info, err := l.service.Wait(ctx)
	if err != nil {
		return err
	}
	return verify(info)
}
