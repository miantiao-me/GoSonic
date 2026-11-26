// Adapted from egoist/mygo-music (AGPL-3.0).
package plugin

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"slices"
	"sync"
	"time"

	"github.com/MoeForge/moejs"
	"github.com/MoeForge/moejs/eventloop"
	"github.com/MoeForge/moejs/webapi"

	"gosonic/internal/music"
	"gosonic/internal/netutil"
)

const (
	callTimeout   = 30 * time.Second
	signInTimeout = 5 * time.Minute
	stuckAfter    = time.Second
	memoryLimit   = 256 << 20
)

type vm struct {
	rt       *moejs.Runtime
	loop     *eventloop.Loop
	api      *webapi.API
	helper   moejs.Value
	inFlight int

	mu       sync.Mutex
	programs map[*program]bool
	closed   bool
}

func (v *vm) close() {
	v.mu.Lock()
	v.closed = true
	v.mu.Unlock()
	v.killPrograms()
	v.api.Close()
	v.loop.Terminate()
}

// Close stops the plugin runtime and terminates any child processes it spawned.
func (p *Plugin) Close() {
	p.starting.Lock()
	defer p.starting.Unlock()
	p.mu.Lock()
	v := p.vm
	p.vm = nil
	p.mu.Unlock()
	if v != nil {
		v.close()
	}
}

const helperBody = `
const fail = (e) => {
  const isObject = e !== null && typeof e === "object";
  bad(String((isObject && e.code) || ""), isObject ? String(e.message || "") : String(e));
};
try {
  Promise.resolve(fn(arg)).then((r) => ok(r === undefined ? null : r), fail);
} catch (e) {
  fail(e);
}`

var helperScript = func() *moejs.Script {
	s, err := moejs.CompileFunction("host-call", "fn, arg, ok, bad", helperBody, moejs.FunctionOptions{})
	if err != nil {
		panic(err)
	}
	return s
}()

func (p *Plugin) running() (*vm, error) {
	if v := p.current(); v != nil {
		return v, nil
	}
	p.starting.Lock()
	defer p.starting.Unlock()
	if v := p.current(); v != nil {
		return v, nil
	}
	v, err := p.start()
	if err != nil {
		return nil, fmt.Errorf("starting plugin %s: %w", p.manifest.ID, err)
	}
	p.mu.Lock()
	p.vm = v
	p.mu.Unlock()
	return v, nil
}

func (p *Plugin) current() *vm {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.vm
}

func (p *Plugin) start() (*vm, error) {
	if err := os.MkdirAll(p.data, 0o700); err != nil {
		return nil, err
	}
	rt := moejs.NewRuntime(moejs.Options{MemoryLimit: memoryLimit})
	loop, err := eventloop.New(rt, eventloop.Options{
		OnError: func(err error) { slog.Warn("plugin runtime error", "plugin", p.manifest.ID, "error", err) },
	})
	if err != nil {
		return nil, err
	}
	p.mu.Lock()
	web := p.webOptions()
	p.mu.Unlock()
	api, err := webapi.Install(loop, web)
	if err != nil {
		return nil, err
	}
	v := &vm{rt: rt, loop: loop, api: api, programs: map[*program]bool{}}
	if err := p.installHost(v); err != nil {
		api.Close()
		return nil, err
	}
	if v.helper, err = rt.RunScript(helperScript); err != nil {
		api.Close()
		return nil, err
	}
	if err := rt.Load(p.mod); err != nil && !errors.Is(err, moejs.ErrModulePending) {
		api.Close()
		return nil, err
	}
	if err := loop.Start(); err != nil {
		api.Close()
		return nil, err
	}
	return v, nil
}

func (p *Plugin) webOptions() webapi.Options {
	hosts := append([]string(nil), p.manifest.Permissions.Network...)
	if len(p.manifest.Permissions.Process) > 0 && p.granted {
		hosts = append(hosts, "127.0.0.1", "localhost")
	}
	if len(hosts) == 0 {
		return webapi.Options{}
	}
	opts := webapi.Options{Client: netutil.NewClient(10 * time.Minute)}
	if slices.Contains(hosts, "*") {
		return opts
	}
	opts.Allow = webapi.AllowHosts(hosts...)
	return opts
}

type answer struct {
	json []byte
	err  error
}

func asError(code, message string) error {
	switch code {
	case "signIn":
		return music.Fail(music.ErrSignIn, message)
	case "setup":
		return music.Fail(music.ErrSetup, message)
	case "unavailable":
		return music.Fail(music.ErrUnavailable, message)
	case "unsupported":
		return music.Fail(music.ErrUnsupported, message)
	default:
		if message == "" {
			return errors.New("the plugin failed")
		}
		return errors.New(message)
	}
}

func (v *vm) ask(method string, params []byte, got func(answer)) {
	rt := v.rt
	fn, ok := rt.Export(method)
	if !ok {
		got(answer{err: music.ErrUnsupported})
		return
	}
	arg := moejs.Undefined()
	if params != nil {
		var err error
		if arg, err = rt.ParseJSON(params); err != nil {
			got(answer{err: err})
			return
		}
	}
	done := func(a answer) {
		got(a)
		v.inFlight--
		v.loop.RunOnLoop(func(rt *moejs.Runtime) {
			if v.inFlight == 0 {
				rt.ReleaseCallData()
			}
		})
	}
	v.inFlight++
	okFn := rt.Function("ok", 1, func(_ *moejs.Realm, _ moejs.Value, args []moejs.Value) (moejs.Value, error) {
		out, err := rt.AppendJSON(nil, moejs.Arg(args, 0))
		done(answer{json: out, err: err})
		return moejs.Undefined(), nil
	})
	badFn := rt.Function("bad", 2, func(_ *moejs.Realm, _ moejs.Value, args []moejs.Value) (moejs.Value, error) {
		done(answer{err: asError(moejs.Arg(args, 0).String(), moejs.Arg(args, 1).String())})
		return moejs.Undefined(), nil
	})
	if _, err := rt.CallFunction(v.helper, moejs.Undefined(), fn, arg, okFn, badFn); err != nil {
		done(answer{err: err})
	}
}

func (p *Plugin) call(method string, params, out any) error {
	return p.callContext(context.Background(), callTimeout, method, params, out)
}

func (p *Plugin) callWithin(timeout time.Duration, method string, params, out any) error {
	return p.callContext(context.Background(), timeout, method, params, out)
}

func (p *Plugin) callContext(ctx context.Context, timeout time.Duration, method string, params, out any) error {
	if !p.exports[method] {
		return music.ErrUnsupported
	}
	if ctx != nil && ctx.Err() != nil {
		return ctx.Err()
	}
	v, err := p.running()
	if err != nil {
		return err
	}
	var encoded []byte
	if params != nil {
		if encoded, err = json.Marshal(params); err != nil {
			return err
		}
	}
	ch := make(chan answer, 1)
	if !v.loop.RunOnLoop(func(*moejs.Runtime) {
		v.ask(method, encoded, func(a answer) { ch <- a })
	}) {
		p.drop(v)
		return errors.New("the plugin stopped; try again")
	}
	timer := time.NewTimer(timeout)
	defer timer.Stop()
	var ctxDone <-chan struct{}
	if ctx != nil {
		ctxDone = ctx.Done()
	}
	select {
	case a := <-ch:
		if a.err != nil {
			return a.err
		}
		if out == nil {
			return nil
		}
		return json.Unmarshal(a.json, out)
	case <-ctxDone:
		return ctx.Err()
	case <-timer.C:
		p.dropIfStuck(v)
		return fmt.Errorf("the plugin didn't answer %s in time", method)
	}
}

func (p *Plugin) dropIfStuck(v *vm) {
	alive := make(chan struct{})
	v.loop.RunOnLoop(func(*moejs.Runtime) { close(alive) })
	select {
	case <-alive:
	case <-time.After(stuckAfter):
		slog.Warn("plugin event loop stuck; restarting", "plugin", p.manifest.ID)
		p.drop(v)
	}
}

func (p *Plugin) drop(v *vm) {
	p.mu.Lock()
	if p.vm == v {
		p.vm = nil
	}
	p.mu.Unlock()
	go v.close()
}
