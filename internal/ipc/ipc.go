// Package ipc — обмен окна и CLI с демоном через unix-сокет: один JSON-запрос, один JSON-ответ.
package ipc

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"time"

	"laz/internal/engine"
	"laz/internal/model"
)

type Request struct {
	Cmd      string          `json:"cmd"`
	ID       string          `json:"id,omitempty"`
	Text     string          `json:"text,omitempty"`
	Name     string          `json:"name,omitempty"`
	Rules    []model.Rule    `json:"rules,omitempty"`
	Settings *model.Settings `json:"settings,omitempty"`
}

type Response struct {
	Error  string           `json:"error,omitempty"`
	Info   string           `json:"info,omitempty"`
	Status *engine.Snapshot `json:"status,omitempty"`
	Logs   []string         `json:"logs,omitempty"`

	Check *engine.CheckResult `json:"check,omitempty"`
}

// Listen создаёт сокет, доступный только владельцу uid: другие пользователи Мака им не управляют.
func Listen(path string, uid int) (net.Listener, error) {
	if err := os.Remove(path); err != nil && !errors.Is(err, os.ErrNotExist) {
		return nil, err
	}
	l, err := net.Listen("unix", path)
	if err != nil {
		return nil, err
	}
	if err = os.Chmod(path, 0o600); err == nil && uid != os.Getuid() {
		err = os.Chown(path, uid, -1)
	}
	if err != nil {
		_ = l.Close()
		return nil, err
	}
	return l, nil
}

// Serve отвечает на запросы. update ставит новую версию службы из указанной папки.
func Serve(ctx context.Context, l net.Listener, e *engine.Engine, update func(dir string) error) error {
	go func() { <-ctx.Done(); _ = l.Close() }()
	for {
		c, err := l.Accept()
		if ctx.Err() != nil {
			return nil
		}
		if err != nil {
			return err
		}
		go func() {
			defer c.Close()
			_ = c.SetDeadline(time.Now().Add(2 * time.Minute))
			var req Request
			var resp Response
			if err := json.NewDecoder(io.LimitReader(c, 4<<20)).Decode(&req); err != nil {
				resp.Error = "непонятный запрос"
			} else if req.Cmd == "update" {
				// Без снимка состояния: новое приложение может не понять его от старой службы.
				if err := update(req.Text); err != nil {
					resp.Error = err.Error()
				}
			} else {
				resp = handle(ctx, e, req)
			}
			_ = json.NewEncoder(c).Encode(resp)
		}()
	}
}

func handle(ctx context.Context, e *engine.Engine, r Request) (resp Response) {
	life := ctx // обновление списков переживает сам запрос
	ctx, cancel := context.WithTimeout(ctx, 110*time.Second)
	defer cancel()
	var err error
	switch r.Cmd {
	case "status":
	case "connect":
		err = e.Connect(r.ID)
	case "disconnect":
		err = e.Disconnect()
	case "ping":
		err = e.Ping(ctx)
	case "add":
		var added, skipped int
		added, skipped, err = e.AddLinks(r.Text)
		resp.Info = fmt.Sprintf("Добавлено: %d, пропущено: %d", added, skipped)
	case "remove":
		err = e.RemoveServer(r.ID)
	case "sub-add":
		err = e.AddSubscription(ctx, r.Text, r.Name)
	case "sub-remove":
		err = e.RemoveSubscription(r.ID)
	case "sub-update":
		err = e.UpdateSubscriptions(ctx, 0)
	case "rules":
		err = e.SetRules(r.Rules)
	case "settings":
		if r.Settings == nil {
			err = errors.New("нет настроек в запросе")
		} else {
			err = e.SetSettings(*r.Settings)
		}
	case "check":
		var c engine.CheckResult
		if c, err = e.Check(ctx, r.Text); err == nil {
			resp.Check = &c
		}
	case "geo-update":
		err = e.StartGeoUpdate(life)
	case "logs":
		resp.Logs = e.Logs()
	default:
		err = errors.New("неизвестная команда")
	}
	if err != nil {
		return Response{Error: err.Error()}
	}
	s := e.Snapshot()
	resp.Status = &s
	return resp
}

func Call(path string, req Request) (Response, error) {
	var resp Response
	c, err := net.Dial("unix", path)
	if err != nil {
		return resp, errors.New("служба Laz не запущена или не установлена")
	}
	defer c.Close()
	if err := json.NewEncoder(c).Encode(req); err != nil {
		return resp, err
	}
	if err := json.NewDecoder(c).Decode(&resp); err != nil {
		return resp, fmt.Errorf("служба не ответила: %w", err)
	}
	if resp.Error != "" {
		return resp, errors.New(resp.Error)
	}
	return resp, nil
}
