package update

import (
	"context"
	"errors"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"sync"
	"sync/atomic"
	"time"
)

var busy = errors.New("已有更新任务正在进行。")
var corrupt = errors.New("安装包校验失败，请重新下载。")
var notInstalled = errors.New("当前程序与安装记录不匹配，请使用手动下载。")

// Only the backend retains the original signed bytes. No path, URL or
// expected digest supplied by a webview is accepted by the installer.
type ticket struct{ Data, Signature []byte }

func (t ticket) artifact() (Artifact, error) {
	current, err := Current()
	if err != nil {
		return Artifact{}, invalid
	}
	m, err := VerifyManifest(PublicKey, t.Data, t.Signature)
	if err != nil || !m.NewerThan(current, true) {
		return Artifact{}, invalid
	}
	name := "H-Reader-v" + m.Version + "-Windows-x64-Setup.exe"
	for _, a := range m.Artifacts {
		if a.Platform == "windows" && a.Arch == "amd64" && a.Name == name && a.Size > 0 && a.Size <= 1<<30 {
			return a, nil
		}
	}
	return Artifact{}, invalid
}

type transfer struct {
	mu         sync.Mutex
	offer      Result
	cancel     context.CancelFunc
	done       chan struct{}
	received   atomic.Int64
	ready      string
	installing bool
}

func (t *transfer) clear() {
	if t.ready != "" {
		os.RemoveAll(t.ready)
		t.ready = ""
	}
	t.received.Store(0)
}

// Shutdown is called by the application, not exposed as a binding.
func Shutdown(s *Service) {
	t := &s.transfer
	t.mu.Lock()
	done := t.done
	if t.cancel != nil {
		t.cancel()
	}
	if !t.installing {
		t.clear()
	}
	t.mu.Unlock()
	if done != nil {
		select {
		case <-done:
		case <-time.After(3 * time.Second):
		}
	}
}

func (s *Service) Progress() int64 { return s.transfer.received.Load() }
func (s *Service) CancelDownload() {
	t := &s.transfer
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.cancel != nil {
		t.cancel()
	} else if !t.installing {
		t.clear()
	}
}

func (s *Service) Download(build int) error {
	if !installed() {
		return notInstalled
	}
	return s.download(build)
}

func (s *Service) download(build int) error {
	t := &s.transfer
	t.mu.Lock()
	if t.cancel != nil || t.installing {
		t.mu.Unlock()
		return busy
	}
	offer := t.offer
	a, err := offer.ticket.artifact()
	if err != nil || offer.Build != build {
		t.mu.Unlock()
		return invalid
	}
	t.clear()
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Minute)
	t.cancel = cancel
	t.done = make(chan struct{})
	t.mu.Unlock()
	defer cancel()
	dir, err := os.MkdirTemp("", "hreader-update-")
	if err == nil {
		path := filepath.Join(dir, "Setup.exe")
		if offer.assetAPI != "" {
			err = download(ctx, path, offer.assetAPI, a, &t.received)
		}
		if offer.assetAPI == "" || (errors.Is(err, unavailable) && ctx.Err() == nil) {
			t.received.Store(0)
			err = download(ctx, path, offer.Download, a, &t.received)
		}
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	t.cancel = nil
	defer close(t.done)
	t.done = nil
	if err != nil || ctx.Err() != nil {
		if dir != "" {
			os.RemoveAll(dir)
		}
		t.received.Store(0)
		if ctx.Err() == context.Canceled {
			return context.Canceled
		}
		if err == corrupt {
			return corrupt
		}
		return errors.New("下载失败，请检查网络和可用磁盘空间后重试。")
	}
	t.ready = dir
	return nil
}

type counter struct {
	ctx context.Context
	n   *atomic.Int64
}

func (c counter) Write(p []byte) (int, error) {
	if err := c.ctx.Err(); err != nil {
		return 0, err
	}
	c.n.Add(int64(len(p)))
	return len(p), nil
}

func download(ctx context.Context, path, url string, a Artifact, n *atomic.Int64) error {
	resp, err := request(ctx, url, true)
	if err != nil {
		return unavailable
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return unavailable
	}
	if resp.ContentLength >= 0 && resp.ContentLength != a.Size {
		return corrupt
	}
	f, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		return err
	}
	// Read at most one excess byte, including when the server streams without a length.
	src := io.TeeReader(io.LimitReader(resp.Body, a.Size+1), io.MultiWriter(f, counter{ctx, n}))
	err = a.Verify(src)
	closeErr := f.Close()
	if err != nil {
		if errors.Is(err, errMismatch) {
			return corrupt
		}
		var disk *os.PathError
		if errors.As(err, &disk) || closeErr != nil {
			return err
		}
		if removeErr := os.Remove(path); removeErr != nil {
			return removeErr
		}
		return unavailable
	}
	return closeErr
}

func (s *Service) RestartAndInstall() error {
	if !installed() {
		return notInstalled
	}
	t := &s.transfer
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.installing || t.cancel != nil {
		return busy
	}
	if t.ready == "" || s.beforeQuit == nil || s.quit == nil {
		return errors.New("请先下载安装包。")
	}
	if err := launchHelper(t.ready, t.offer.ticket, s.beforeQuit); err != nil {
		return err
	}
	t.installing = true
	go s.quit()
	return nil
}
