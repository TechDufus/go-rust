package interp

import (
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"syscall"

	"github.com/TechDufus/go-rust/syntax"
)

// Leaf natives of the prelude's std::process (interp/prelude.rs): the
// Command, Child and pipe types are written in Rust over these. Parent pipe
// ends are tracked by fd number, as the native backend's raw fds are.

var (
	procMu    sync.Mutex
	procFiles = map[int]*os.File{}
)

func procFile(fd int) *os.File {
	procMu.Lock()
	defer procMu.Unlock()
	return procFiles[fd]
}

// procLookPath finds prog on the child's PATH (else the parent's), as a
// program name without a slash is resolved by std.
func procLookPath(prog string, env []string) (string, error) {
	if strings.Contains(prog, "/") {
		return prog, nil
	}
	path := os.Getenv("PATH")
	for _, kv := range env {
		if v, ok := strings.CutPrefix(kv, "PATH="); ok {
			path = v
		}
	}
	for _, dir := range filepath.SplitList(path) {
		if dir == "" {
			dir = "."
		}
		p := filepath.Join(dir, prog)
		if fi, err := os.Stat(p); err == nil && !fi.IsDir() && fi.Mode()&0o111 != 0 {
			return p, nil
		}
	}
	return "", syscall.ENOENT
}

func init() {
	const inherit, piped = 0, 1
	freeFns["std::process::__gr_proc_spawn"] = func(in *Interp, args []Value, want *Ty) Value {
		argv := strings.Split(deref(args[0]).Str(), "\x00")
		var env []string
		if s := deref(args[1]).Str(); s != "" {
			env = strings.Split(strings.TrimSuffix(s, "\x00"), "\x00")
		}
		cwd := deref(args[2]).Str()
		prog, err := procLookPath(argv[0], env)
		if err != nil {
			return in.fsErr(err)
		}
		in.g.Stdout.Flush()
		std := []*os.File{os.Stdin, os.Stdout, os.Stderr}
		child := make([]*os.File, 3)
		parent := []int{-1, -1, -1}
		var opened []*os.File
		closeAll := func() {
			for _, f := range opened {
				f.Close()
			}
		}
		for i := 0; i < 3; i++ {
			switch deref(args[3+i]).Int() {
			case inherit:
				child[i] = std[i]
			case piped:
				r, w, err := os.Pipe()
				if err != nil {
					closeAll()
					return in.fsErr(err)
				}
				own, theirs := w, r
				if i > 0 {
					own, theirs = r, w
				}
				child[i] = theirs
				opened = append(opened, theirs)
				fd := int(own.Fd())
				procMu.Lock()
				procFiles[fd] = own
				procMu.Unlock()
				parent[i] = fd
			default:
				f, err := os.OpenFile(os.DevNull, os.O_RDWR, 0)
				if err != nil {
					closeAll()
					return in.fsErr(err)
				}
				child[i] = f
				opened = append(opened, f)
			}
		}
		p, err := os.StartProcess(prog, argv, &os.ProcAttr{Dir: cwd, Env: env, Files: child})
		closeAll()
		if err != nil {
			for _, fd := range parent {
				if f := procFile(fd); f != nil {
					f.Close()
				}
			}
			var pe *os.PathError
			if errors.As(err, &pe) {
				err = pe.Err
			}
			return in.fsErr(err)
		}
		pid := int64(p.Pid)
		p.Release()
		// The pipe ends close when their Child{Stdin,Stdout,Stderr} drops
		// (a reader of the child's stdin sees EOF then): turn on the drop
		// tracking the prelude's own Drop impls leave off.
		if parent[0] >= 0 || parent[1] >= 0 || parent[2] >= 0 {
			in.g.anyDrop = true
		}
		return okV(tupleV(intV(I64, pid), intV(I64, int64(parent[0])), intV(I64, int64(parent[1])), intV(I64, int64(parent[2]))))
	}
	freeFns["std::process::__gr_proc_wait"] = func(in *Interp, args []Value, want *Ty) Value {
		pid := int(deref(args[0]).Int())
		opts := syscall.WNOHANG
		if deref(args[1]).N != 0 {
			opts = 0
		}
		for {
			var ws syscall.WaitStatus
			got, err := syscall.Wait4(pid, &ws, opts, nil)
			if err == syscall.EINTR {
				continue
			}
			if err != nil {
				return in.fsErr(err)
			}
			if got == 0 {
				return okV(intV(I64, -1))
			}
			return okV(intV(I64, int64(uint32(ws))))
		}
	}
	freeFns["std::process::__gr_proc_kill"] = func(in *Interp, args []Value, want *Ty) Value {
		if err := syscall.Kill(int(deref(args[0]).Int()), syscall.SIGKILL); err != nil {
			return in.fsErr(err)
		}
		return okV(unitV)
	}
	freeFns["std::process::__gr_proc_read"] = func(in *Interp, args []Value, want *Ty) Value {
		f := procFile(deref(args[0]).Int())
		l := vecPlace(args[1])
		buf := make([]byte, len(l.E))
		n, err := f.Read(buf)
		if err != nil && err != io.EOF {
			return in.fsErr(err)
		}
		for i := 0; i < n; i++ {
			l.E[i] = uintV(U8, uint64(buf[i]))
		}
		return okV(usizeV(n))
	}
	freeFns["std::process::__gr_proc_write"] = func(in *Interp, args []Value, want *Ty) Value {
		f := procFile(deref(args[0]).Int())
		n, err := f.Write(in.bytesOf(args[1], syntax.Pos{}))
		if err != nil {
			return in.fsErr(err)
		}
		return okV(usizeV(n))
	}
	freeFns["std::process::__gr_proc_close"] = func(in *Interp, args []Value, want *Ty) Value {
		fd := deref(args[0]).Int()
		procMu.Lock()
		f := procFiles[fd]
		delete(procFiles, fd)
		procMu.Unlock()
		if f != nil {
			f.Close()
		}
		return unitV
	}
	// Both captured streams are drained at once, so a child filling one
	// pipe while the other is read cannot deadlock.
	freeFns["std::process::__gr_proc_read2"] = func(in *Interp, args []Value, want *Ty) Value {
		var outs [2][]byte
		var errs [2]error
		var wg sync.WaitGroup
		for i := 0; i < 2; i++ {
			fd := deref(args[i]).Int()
			if fd < 0 {
				continue
			}
			procMu.Lock()
			f := procFiles[fd]
			delete(procFiles, fd)
			procMu.Unlock()
			wg.Add(1)
			go func(i int, f *os.File) {
				defer wg.Done()
				outs[i], errs[i] = io.ReadAll(f)
				f.Close()
			}(i, f)
		}
		wg.Wait()
		for _, err := range errs {
			if err != nil {
				return in.fsErr(err)
			}
		}
		return okV(tupleV(vecV(byteVals(outs[0])), vecV(byteVals(outs[1]))))
	}
}
