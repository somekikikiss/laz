package xray

import (
	"bufio"
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"time"
)

// Runner запускает Xray из папки Dir.
type Runner struct {
	Dir    string
	Assets string // папка с geoip.dat и geosite.dat; пусто — Dir
	GID    int    // отдельная группа, по ней kill switch узнаёт трафик Xray; 0 — не менять
	Log    func(string)
	Binary string   // полный путь к xray; пусто — Dir/xray
	TunFD  *os.File // готовый туннель от системы (Android)
}

func (r Runner) binary() string {
	if r.Binary != "" {
		return r.Binary
	}
	return filepath.Join(r.Dir, binaryName)
}

func (r Runner) env() []string {
	return append([]string{"XRAY_LOCATION_ASSET=" + r.assets()}, baseEnv()...)
}

func (r Runner) assets() string {
	if r.Assets != "" {
		return r.Assets
	}
	return r.Dir
}

type Process struct {
	cmd  *exec.Cmd
	done chan struct{}
	err  error
}

// Start передаёт конфиг через stdin: ключи не попадают ни на диск, ни в список процессов.
func (r Runner) Start(config []byte, probe Probe) (*Process, error) {
	cmd := exec.Command(r.binary(), "run", "-c", "stdin:")
	cmd.Env = r.env()
	if r.TunFD != nil { // дочерний процесс получает его под номером 3
		cmd.ExtraFiles = []*os.File{r.TunFD}
		cmd.Env = append(cmd.Env, "xray.tun.fd=3")
	}
	cmd.Dir = r.Dir
	cmd.Stdin = bytes.NewReader(config)
	setProcAttr(cmd, r.GID)
	out, err := cmd.StdoutPipe()
	if err != nil {
		return nil, err
	}
	cmd.Stderr = cmd.Stdout
	if err := cmd.Start(); err != nil {
		return nil, fmt.Errorf("не удалось запустить Xray: %w", err)
	}
	bindLifetime(cmd.Process)
	p := &Process{cmd: cmd, done: make(chan struct{})}
	last := make(chan string, 1)
	go func() {
		var line string
		sc := bufio.NewScanner(out)
		sc.Buffer(nil, 1<<20)
		for sc.Scan() {
			line = sc.Text()
			if r.Log != nil && strings.Contains(line, "[") && !strings.Contains(line, "[Info]") { // без приветствия Xray
				r.Log(line)
			}
		}
		last <- line
		p.err = cmd.Wait()
		close(p.done)
	}()

	deadline := time.Now().Add(10 * time.Second)
	addr := fmt.Sprintf("127.0.0.1:%d", probe.Port)
	for time.Now().Before(deadline) {
		select {
		case <-p.done:
			return nil, fmt.Errorf("Xray не запустился: %s", <-last)
		case <-time.After(50 * time.Millisecond):
		}
		if c, err := net.DialTimeout("tcp", addr, time.Second); err == nil {
			_ = c.Close()
			return p, nil
		}
	}
	p.Stop()
	return nil, fmt.Errorf("Xray не ответил за 10 секунд")
}

var missingListRe = regexp.MustCompile(`failed to check code (\S+) from (\S+)`)

// Test проверяет конфиг, ничего не запуская.
func (r Runner) Test(config []byte) error {
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, r.binary(), "run", "-test", "-c", "stdin:")
	setProcAttr(cmd, 0)
	cmd.Env = r.env()
	cmd.Stdin = bytes.NewReader(config)
	out, err := cmd.CombinedOutput()
	if err != nil {
		if m := missingListRe.FindStringSubmatch(string(out)); m != nil {
			return fmt.Errorf("в %s нет списка %q", m[2], strings.ToLower(m[1]))
		}
		lines := strings.Split(strings.TrimSpace(string(out)), "\n")
		last := lines[len(lines)-1]
		if i := strings.LastIndex(last, " > "); i >= 0 {
			last = last[i+3:]
		}
		return fmt.Errorf("Xray не принял правила: %s", last)
	}
	return nil
}

func (p *Process) Done() <-chan struct{} { return p.done }

func (p *Process) Stop() {
	terminate(p.cmd.Process)
	select {
	case <-p.done:
	case <-time.After(3 * time.Second):
		_ = p.cmd.Process.Kill()
		<-p.done
	}
}

func NewProbe() (Probe, error) {
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return Probe{}, err
	}
	defer l.Close()
	b := make([]byte, 24)
	if _, err := rand.Read(b); err != nil {
		return Probe{}, err
	}
	return Probe{Port: l.Addr().(*net.TCPAddr).Port, Password: hex.EncodeToString(b)}, nil
}

func (p Probe) transport(user string) *http.Transport {
	return &http.Transport{
		Proxy: http.ProxyURL(&url.URL{
			Scheme: "socks5h", User: url.UserPassword(user, p.Password), Host: fmt.Sprintf("127.0.0.1:%d", p.Port),
		}),
		TLSHandshakeTimeout: 8 * time.Second,
	}
}

// Client возвращает HTTP-клиент, который ходит только через VPN-сервер.
func (p Probe) Client() *http.Client {
	tr := p.transport(probeUser)
	tr.ForceAttemptHTTP2 = true
	tr.IdleConnTimeout = 90 * time.Second
	return &http.Client{Transport: tr}
}

// Delay делает один HTTPS-запрос через сервер user и возвращает его длительность.
func (p Probe) Delay(ctx context.Context, user, target string) (time.Duration, error) {
	if user == "" {
		user = probeUser
	}
	tr := p.transport(user)
	tr.DisableKeepAlives = true
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, target, nil)
	if err != nil {
		return 0, err
	}
	start := time.Now()
	resp, err := tr.RoundTrip(req)
	if err != nil {
		return 0, err
	}
	_ = resp.Body.Close()
	if resp.StatusCode >= 400 {
		return 0, fmt.Errorf("проверка вернула HTTP %d", resp.StatusCode)
	}
	return time.Since(start), nil
}
