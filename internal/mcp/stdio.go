package mcp

import (
	"bufio"
	"bytes"
	"context"
	"io"
	"sync"
)

// ServeStdio serves newline-delimited JSON-RPC on r/w until EOF or context
// cancellation. Diagnostics belong on logw; protocol output only goes to w.
func ServeStdio(ctx context.Context, srv *Server, r io.Reader, w io.Writer, logw io.Writer) error {
	sess := srv.NewSession()
	scanner := bufio.NewScanner(r)
	scanner.Buffer(make([]byte, 64*1024), 16<<20)

	var (
		wg       sync.WaitGroup
		writeMu  sync.Mutex
		errMu    sync.Mutex
		firstErr error
	)
	setErr := func(err error) {
		errMu.Lock()
		if firstErr == nil {
			firstErr = err
		}
		errMu.Unlock()
	}

	readDone := make(chan struct{})
	defer close(readDone)
	if closer, ok := r.(io.Closer); ok {
		go func() {
			select {
			case <-ctx.Done():
				_ = closer.Close()
			case <-readDone:
			}
		}()
	}

	for scanner.Scan() {
		line := bytes.TrimSpace(scanner.Bytes())
		if len(line) == 0 {
			continue
		}
		msg := append([]byte(nil), line...)
		wg.Add(1)
		go func() {
			defer wg.Done()
			out, ok := sess.Handle(ctx, msg)
			if !ok {
				return
			}
			writeMu.Lock()
			defer writeMu.Unlock()
			if _, err := w.Write(append(out, '\n')); err != nil {
				setErr(err)
			}
		}()
	}
	scanErr := scanner.Err()
	wg.Wait()

	if ctx.Err() != nil {
		return nil
	}
	if scanErr != nil {
		return scanErr
	}
	errMu.Lock()
	defer errMu.Unlock()
	return firstErr
}
