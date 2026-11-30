// Adapted from egoist/mygo-music (AGPL-3.0).
package plugin

import (
	"bufio"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"

	"github.com/MoeForge/moejs"

	"gosonic/internal/netutil"
)

type program struct {
	cmd   *exec.Cmd
	stdin io.WriteCloser
	lines chan string
	done  chan error
}

func (v *vm) killPrograms() {
	v.mu.Lock()
	programs := v.programs
	v.programs = map[*program]bool{}
	v.mu.Unlock()
	for pr := range programs {
		_ = pr.cmd.Process.Kill()
	}
}

func (p *Plugin) spawn(v *vm) native {
	return func(_ *moejs.Realm, _ moejs.Value, args []moejs.Value) (moejs.Value, error) {
		programs := p.manifest.Permissions.Process
		if len(programs) == 0 {
			return moejs.Undefined(), errors.New("spawn needs the process permission")
		}
		if !p.Granted() {
			return moejs.Undefined(), errors.New("the listener hasn't allowed this plugin to start programs")
		}
		rt := v.rt
		command := moejs.Arg(args, 0).String()
		var cmdArgs []string
		if len(args) > 1 {
			if err := rt.ToGoInto(args[1], &cmdArgs); err != nil {
				return moejs.Undefined(), err
			}
		}
		if !filepath.IsAbs(command) && strings.ContainsAny(command, `/\`) {
			command = filepath.Join(p.dir, command)
		}
		if !programs.Allows(p.dir, command) {
			return moejs.Undefined(), fmt.Errorf("%s isn't in the plugin's process permission", moejs.Arg(args, 0).String())
		}
		cmd := exec.Command(command, cmdArgs...)
		cmd.Dir = p.dir
		if env := netutil.ChildProxyEnv(os.Environ()); env != nil {
			cmd.Env = env
		}
		hideConsole(cmd)
		stderr := &tailWriter{to: logWriter{p.manifest.ID}}
		cmd.Stderr = stderr
		stdin, err := cmd.StdinPipe()
		if err != nil {
			return moejs.Undefined(), err
		}
		stdout, err := cmd.StdoutPipe()
		if err != nil {
			return moejs.Undefined(), err
		}
		if err := cmd.Start(); err != nil {
			return moejs.Undefined(), err
		}
		pr := &program{cmd: cmd, stdin: stdin, lines: make(chan string, 256), done: make(chan error, 1)}
		v.mu.Lock()
		closed := v.closed
		if !closed {
			v.programs[pr] = true
		}
		v.mu.Unlock()
		if closed {
			_ = cmd.Process.Kill()
		}
		go func() {
			sc := bufio.NewScanner(stdout)
			sc.Buffer(make([]byte, 64*1024), 64*1024*1024)
			for sc.Scan() {
				pr.lines <- sc.Text()
			}
			close(pr.lines)
			err := cmd.Wait()
			v.mu.Lock()
			delete(v.programs, pr)
			v.mu.Unlock()
			pr.done <- err
			close(pr.done)
		}()
		return rt.FromGo(map[string]any{
			"pid": cmd.Process.Pid,
			"errorOutput": moejs.NativeFunc(func(*moejs.Realm, moejs.Value, []moejs.Value) (moejs.Value, error) {
				return moejs.String(stderr.String()), nil
			}),
			"write": moejs.NativeFunc(func(_ *moejs.Realm, _ moejs.Value, a []moejs.Value) (moejs.Value, error) {
				_, err := io.WriteString(stdin, moejs.Arg(a, 0).String())
				return moejs.Undefined(), err
			}),
			"closeStdin": moejs.NativeFunc(func(*moejs.Realm, moejs.Value, []moejs.Value) (moejs.Value, error) {
				return moejs.Undefined(), stdin.Close()
			}),
			"kill": moejs.NativeFunc(func(*moejs.Realm, moejs.Value, []moejs.Value) (moejs.Value, error) {
				return moejs.Undefined(), cmd.Process.Kill()
			}),
			"readLine": moejs.NativeFunc(func(*moejs.Realm, moejs.Value, []moejs.Value) (moejs.Value, error) {
				promise, settle := v.loop.NewPromise()
				go func() {
					line, ok := <-pr.lines
					settle(func(rt *moejs.Runtime) (moejs.Value, error) {
						if !ok {
							return moejs.Null(), nil
						}
						return moejs.String(line), nil
					})
				}()
				return promise, nil
			}),
			"wait": moejs.NativeFunc(func(*moejs.Realm, moejs.Value, []moejs.Value) (moejs.Value, error) {
				promise, settle := v.loop.NewPromise()
				go func() {
					err := <-pr.done
					settle(func(rt *moejs.Runtime) (moejs.Value, error) {
						code := 0
						var exit *exec.ExitError
						if errors.As(err, &exit) {
							code = exit.ExitCode()
						}
						return rt.FromGo(code)
					})
				}()
				return promise, nil
			}),
		})
	}
}

type tailWriter struct {
	to   io.Writer
	mu   sync.Mutex
	tail []byte
}

const tailSize = 8 << 10

func (w *tailWriter) Write(b []byte) (int, error) {
	w.mu.Lock()
	w.tail = append(w.tail, b...)
	if len(w.tail) > tailSize {
		w.tail = append(w.tail[:0], w.tail[len(w.tail)-tailSize:]...)
	}
	w.mu.Unlock()
	return w.to.Write(b)
}

func (w *tailWriter) String() string {
	w.mu.Lock()
	defer w.mu.Unlock()
	return string(w.tail)
}

type logWriter struct{ id string }

func (w logWriter) Write(b []byte) (int, error) {
	slog.Info("plugin stderr", "plugin", w.id, "msg", strings.TrimRight(string(b), "\n"))
	return len(b), nil
}
