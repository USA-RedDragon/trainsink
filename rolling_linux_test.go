package main

import (
	"bufio"
	"bytes"
	"database/sql"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"syscall"
	"testing"
	"time"
)

const (
	artifact = "/v1/artifacts/roll/model/1/weights"
	batch    = "/v1/batch"
	ready    = "/readyz"
	drain    = time.Second
)

func TestRollingChild(t *testing.T) {
	t.Parallel()
	if os.Getenv("ROLLING_CHILD") == "1" {
		os.Args = os.Args[:1]
		main()
	}
}

func rollingDB(t *testing.T, dir string) *sql.DB {
	t.Helper()
	db, err := sql.Open("sqlite", filepath.Join(dir, "roll.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	files, err := filepath.Glob("migrations/sqlite/*.sql")
	if err != nil || len(files) == 0 {
		t.Fatalf("SQLite migrations: %v, %v", files, err)
	}
	for _, file := range files {
		data, err := os.ReadFile(file)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := db.ExecContext(t.Context(), string(data)); err != nil {
			t.Fatalf("%s: %v", file, err)
		}
	}
	return db
}

type replica struct {
	addr string
	cmd  *exec.Cmd
	done chan struct{}
	exit error
}

func startReplica(t *testing.T, dir string, timeout time.Duration) *replica {
	t.Helper()
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	cmd := exec.CommandContext(t.Context(), exe, "-test.run=^TestRollingChild$")
	cmd.Dir = dir
	cmd.Env = []string{
		"ROLLING_CHILD=1", "TMPDIR=" + dir, "GORACE=atexit_sleep_ms=0",
		"TRAINSINK_HTTP_BIND=127.0.0.1", "TRAINSINK_HTTP_PORT=0", "TRAINSINK_TOKENS=roll",
		"TRAINSINK_HTTP_DRAIN_DELAY=" + drain.String(), "TRAINSINK_HTTP_SHUTDOWN_TIMEOUT=" + timeout.String(),
		"TRAINSINK_PERSISTENCE_DATABASE_DRIVER=sqlite", "TRAINSINK_PERSISTENCE_DATABASE_SQLITE_PATH=roll.db",
		"TRAINSINK_PERSISTENCE_UPLOADS_DRIVER=filesystem", "TRAINSINK_PERSISTENCE_UPLOADS_FILESYSTEM_DIRECTORY=uploads",
	}
	var logs bytes.Buffer
	reader, writer := io.Pipe()
	cmd.Stdout = io.MultiWriter(&logs, writer)
	cmd.Stderr = cmd.Stdout
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	s := &replica{cmd: cmd, done: make(chan struct{})}
	addr := make(chan string, 1)
	go func() {
		pattern := regexp.MustCompile(`listening\s+address="?(127\.0\.0\.1:\d+)`)
		scanner := bufio.NewScanner(reader)
		for scanner.Scan() {
			if m := pattern.FindStringSubmatch(scanner.Text()); m != nil {
				addr <- m[1]
				break
			}
		}
		_, _ = io.Copy(io.Discard, reader)
	}()
	go func() { s.exit = cmd.Wait(); _ = writer.Close(); close(s.done) }()
	t.Cleanup(func() {
		_ = cmd.Process.Kill()
		<-s.done
		if t.Failed() {
			t.Log(logs.String())
		}
	})
	select {
	case s.addr = <-addr:
	case <-s.done:
		t.Fatalf("server exited during startup: %v", s.exit)
	case <-time.After(5 * time.Second):
		t.Fatal("no listening address")
	}
	s.request(t, http.MethodGet, ready, "")
	return s
}

func (s *replica) request(t *testing.T, method, path, body string) string {
	t.Helper()
	req, err := http.NewRequestWithContext(t.Context(), method, "http://"+s.addr+path, strings.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Authorization", "Bearer roll")
	req.Close = true
	client := http.Client{Timeout: 2 * time.Second}
	resp, err := client.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(resp.Body)
	if err != nil || resp.StatusCode != http.StatusOK {
		t.Fatalf("%s %s: %s %s %v", method, path, resp.Status, data, err)
	}
	return string(data)
}

func (s *replica) post(t *testing.T, step int) {
	t.Helper()
	s.request(t, http.MethodPost, batch, point(step))
}

func point(step int) string {
	return fmt.Sprintf(`{"run":{"name":"roll"},"step":%d,"metrics":{"loss":%d}}`, step, step*2)
}

type partial struct {
	net.Conn
	reader *bufio.Reader
	tail   string
}

func (s *replica) begin(t *testing.T, method, path, body string) partial {
	t.Helper()
	dialer := net.Dialer{Timeout: time.Second}
	conn, err := dialer.DialContext(t.Context(), "tcp", s.addr)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = conn.Close() })
	if err := conn.SetDeadline(time.Now().Add(8 * time.Second)); err != nil {
		t.Fatal(err)
	}
	_, err = fmt.Fprintf(conn, "%s %s HTTP/1.1\r\nHost: %s\r\nAuthorization: Bearer roll\r\nExpect: 100-continue\r\nContent-Length: %d\r\n\r\n", method, path, s.addr, len(body))
	if err != nil {
		t.Fatal(err)
	}
	reader := bufio.NewReader(conn)
	readStatus(t, reader, http.StatusContinue)
	if _, err := io.WriteString(conn, body[:len(body)-1]); err != nil {
		t.Fatal(err)
	}
	return partial{conn, reader, body[len(body)-1:]}
}

func readStatus(t *testing.T, r *bufio.Reader, want int) {
	t.Helper()
	resp, err := http.ReadResponse(r, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != want {
		t.Fatalf("got %s, want %d", resp.Status, want)
	}
}

func (p partial) finish(t *testing.T) {
	t.Helper()
	if _, err := io.WriteString(p.Conn, p.tail); err != nil {
		t.Fatal(err)
	}
	readStatus(t, p.reader, http.StatusOK)
}

func (s *replica) terminate(t *testing.T) {
	t.Helper()
	start := time.Now()
	if err := s.cmd.Process.Signal(syscall.SIGTERM); err != nil {
		t.Fatal(err)
	}
	tick := time.NewTicker(10 * time.Millisecond)
	defer tick.Stop()
	client := http.Client{Timeout: time.Second}
	for time.Since(start) < drain/2 {
		req, err := http.NewRequestWithContext(t.Context(), http.MethodGet, "http://"+s.addr+ready, nil)
		if err != nil {
			t.Fatal(err)
		}
		req.Close = true
		resp, err := client.Do(req)
		if err != nil {
			t.Fatalf("listener closed before readiness changed: %v", err)
		}
		_ = resp.Body.Close()
		if resp.StatusCode == http.StatusServiceUnavailable {
			return
		}
		if resp.StatusCode != http.StatusOK {
			t.Fatal(resp.Status)
		}
		<-tick.C
	}
	t.Fatal("readiness did not promptly return 503")
}

func (s *replica) waitClosed(t *testing.T) {
	t.Helper()
	dialer := net.Dialer{Timeout: time.Second}
	tick := time.NewTicker(20 * time.Millisecond)
	defer tick.Stop()
	deadline := time.After(3 * time.Second)
	for {
		conn, err := dialer.DialContext(t.Context(), "tcp", s.addr)
		if errors.Is(err, syscall.ECONNREFUSED) {
			return
		}
		if err == nil {
			_ = conn.Close()
		} else if !errors.Is(err, syscall.ECONNRESET) {
			t.Fatal(err)
		}
		select {
		case <-tick.C:
		case <-deadline:
			t.Fatal("still accepting connections after drain")
		}
	}
}

func assertPoints(t *testing.T, db *sql.DB, want int) {
	t.Helper()
	rows, err := db.QueryContext(t.Context(), `SELECT runs.name,metrics.name,step,value FROM points JOIN runs ON runs.id=run_id JOIN metrics ON metrics.id=metric_id ORDER BY step`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var n int
	for rows.Next() {
		n++
		var run, metric string
		var step, value int
		if err := rows.Scan(&run, &metric, &step, &value); err != nil {
			t.Fatal(err)
		}
		if run != "roll" || metric != "loss" || step != n || value != 2*n {
			t.Fatalf("unexpected point #%d: %s %s %d %d", n, run, metric, step, value)
		}
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	if n != want {
		t.Fatalf("got %d points, want %d", n, want)
	}
}

func TestRollingDrain(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	db := rollingDB(t, dir)
	old := startReplica(t, dir, 4*time.Second)
	live := startReplica(t, dir, 4*time.Second)
	old.post(t, 1)
	put := old.begin(t, http.MethodPut, artifact, "checkpoint")
	post := old.begin(t, http.MethodPost, batch, point(2))
	start := time.Now()
	old.terminate(t)
	old.post(t, 3)
	live.post(t, 4)
	old.waitClosed(t)
	if elapsed := time.Since(start); elapsed < drain {
		t.Fatalf("listener closed after %s, before %s drain elapsed", elapsed, drain)
	}
	post.finish(t)
	put.finish(t)
	select {
	case <-old.done:
		if old.exit != nil {
			t.Fatal(old.exit)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("server failed to exit after drain")
	}
	live.request(t, http.MethodGet, ready, "")
	if got := live.request(t, http.MethodGet, artifact, ""); got != "checkpoint" {
		t.Fatalf("downloaded %q", got)
	}
	assertPoints(t, db, 4)
	live.post(t, 1)
	live.post(t, 2)
	live.post(t, 5)
	assertPoints(t, db, 5)
}

func TestRollingTimeoutReplay(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	db := rollingDB(t, dir)
	const timeout = 300 * time.Millisecond
	old := startReplica(t, dir, timeout)
	live := startReplica(t, dir, 4*time.Second)
	old.post(t, 1)
	put := old.begin(t, http.MethodPut, artifact, "unfinished")
	post := old.begin(t, http.MethodPost, batch, point(2))
	objectDir := filepath.Join(dir, "uploads/roll/model/1")
	files, err := os.ReadDir(objectDir)
	if err != nil || len(files) != 1 {
		t.Fatalf("expected one in-progress upload: %v, %v", files, err)
	}
	start := time.Now()
	old.terminate(t)
	live.post(t, 3)
	select {
	case <-old.done:
		if elapsed := time.Since(start); elapsed < drain+timeout {
			t.Fatalf("blocked handlers cut off early after %s", elapsed)
		}
		if old.exit != nil && old.cmd.ProcessState.ExitCode() != 1 {
			t.Fatal(old.exit)
		}
	case <-time.After(4 * time.Second):
		t.Fatal("shutdown timeout did not stop blocked handlers")
	}
	for _, p := range []partial{put, post} {
		if _, err := p.reader.ReadByte(); !errors.Is(err, io.EOF) && !errors.Is(err, syscall.ECONNRESET) {
			t.Fatalf("expected interrupted request, got %v", err)
		}
	}
	files, err = os.ReadDir(objectDir)
	if err != nil || len(files) != 0 {
		t.Fatalf("aborted upload left files: %v, %v", files, err)
	}
	live.request(t, http.MethodGet, ready, "")
	live.post(t, 2)
	live.post(t, 2)
	live.post(t, 1)
	assertPoints(t, db, 3)
	for range 2 {
		live.request(t, http.MethodPut, artifact, "unfinished")
	}
	var count int
	if err := db.QueryRowContext(t.Context(), `SELECT count(*) FROM artifacts`).Scan(&count); err != nil || count != 1 {
		t.Fatalf("replayed artifact: rows=%d err=%v", count, err)
	}
	if got := live.request(t, http.MethodGet, artifact, ""); got != "unfinished" {
		t.Fatalf("replayed object: %q", got)
	}
}
