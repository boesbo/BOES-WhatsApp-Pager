package main

import (
	"bufio"
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net/url"
	"os"
	"os/signal"
	"path/filepath"
	"sync"
	"syscall"
	"time"

	_ "github.com/mattn/go-sqlite3"
	"go.mau.fi/whatsmeow"
	"go.mau.fi/whatsmeow/store"
	"go.mau.fi/whatsmeow/store/sqlstore"
	"go.mau.fi/whatsmeow/types/events"
)

type snapshot struct {
	Status      string          `json:"status"`
	QR          string          `json:"qr,omitempty"`
	GroupsState string          `json:"groupsState"`
	Filters     map[string]bool `json:"filters"`
	Groups      []group         `json:"groups"`
	Pending     int             `json:"pending"`
}

type service struct {
	accountEvents
	db              *sql.DB
	output          io.Writer
	mu              sync.Mutex
	view            snapshot
	last            []byte
	replay          bool
	groupGeneration uint64
}

func (s *service) publishLocked() {
	err := inLedger(s.db, func(l *ledger) error {
		var err error
		s.view.Filters, s.view.Groups, s.view.Pending, err = l.loadView()
		return err
	})
	if err != nil {
		s.view.Status = "storageError"
		s.view.QR = ""
	}
	data, err := json.Marshal(s.view)
	if err == nil && !bytes.Equal(s.last, data) {
		s.last = data
		fmt.Fprintln(s.output, string(data))
	}
}

func (s *service) change(work func(*ledger) error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := inLedger(s.db, work); err != nil {
		s.view.Status = "storageError"
		s.view.QR = ""
	}
	s.publishLocked()
}

func (s *service) status(state, qr string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.view.Status = state
	s.view.QR = qr
	s.publishLocked()
}

func (s *service) refreshGroups() {
	s.mu.Lock()
	if s.view.GroupsState == "loading" || !s.client.IsLoggedIn() {
		s.mu.Unlock()
		return
	}
	s.view.GroupsState = "loading"
	generation := s.groupGeneration
	s.publishLocked()
	s.mu.Unlock()
	go func() {
		ctx, cancel := context.WithTimeout(s.ctx, 25*time.Second)
		defer cancel()
		joined, err := s.client.GetJoinedGroups(ctx)
		s.mu.Lock()
		defer s.mu.Unlock()
		if s.ctx.Err() != nil || generation != s.groupGeneration {
			return
		}
		if err != nil {
			s.view.GroupsState = "error"
		} else {
			groups := make([]group, 0, len(joined))
			for _, g := range joined {
				groups = append(groups, group{ID: g.JID.String(), Name: g.Name})
			}
			if err = inLedger(s.db, func(l *ledger) error { return l.replaceGroups(groups) }); err != nil {
				s.view.Status = "storageError"
				s.view.GroupsState = "error"
			} else {
				s.view.GroupsState = "ready"
			}
		}
		s.publishLocked()
	}()
}

func (s *service) event(event any) {
	switch e := event.(type) {
	case *events.PairSuccess:
		s.change(func(l *ledger) error {
			s.view.Status = "connecting"
			s.view.QR = ""
			return l.account(e.ID.ToNonAD().String(), time.Now().Unix(), false)
		})
	case *events.Connected:
		s.change(func(l *ledger) error {
			s.view.Status = "online"
			s.view.QR = ""
			s.groupGeneration++
			s.view.GroupsState = "idle"
			return l.account(s.client.Store.GetJID().ToNonAD().String(), time.Now().Unix(), false)
		})
		s.refreshGroups()
	case *events.OfflineSyncPreview:
		s.change(func(l *ledger) error { s.replay = true; s.view.Status = "syncing"; return nil })
	case *events.OfflineSyncCompleted:
		s.change(func(l *ledger) error { s.replay = false; s.view.Status = "online"; return nil })
	case *events.Disconnected:
		s.change(func(l *ledger) error {
			s.groupGeneration++
			s.view.GroupsState = "idle"
			s.replay = false
			switch s.view.Status {
			case "online", "syncing", "connecting", "pairing":
				s.view.Status = "offline"
				s.view.QR = ""
			}
			return nil
		})
	case *events.LoggedOut:
		s.change(func(l *ledger) error {
			s.groupGeneration++
			s.view.GroupsState = "idle"
			s.view.Status = "loggedOut"
			s.view.QR = ""
			return l.account("", time.Now().Unix(), false)
		})
	case *events.ClientOutdated:
		s.status("outdated", "")
	case *events.TemporaryBan:
		s.status("restricted", "")
	case events.PermanentDisconnect:
		s.status("connectionError", "")
	case *events.Message:
		s.change(func(l *ledger) error { return s.message(l, e, !s.replay && e.SourceWebMsg == nil && e.RetryCount == 0) })
	case *events.Receipt:
		s.change(func(l *ledger) error { return s.receipt(l, e) })
	case *events.MarkChatAsRead:
		if e.Action.GetRead() {
			s.change(func(l *ledger) error { return s.readRange(l, e.JID, e.Action.GetMessageRange(), e.Timestamp.Unix()) })
		}
	case *events.ClearChat:
		s.change(func(l *ledger) error { return s.readRange(l, e.JID, e.Action.GetMessageRange(), e.Timestamp.Unix()) })
	case *events.DeleteChat:
		s.change(func(l *ledger) error { return s.readRange(l, e.JID, e.Action.GetMessageRange(), e.Timestamp.Unix()) })
	case *events.DeleteForMe:
		s.change(func(l *ledger) error {
			chat, err := s.chat(l, e.ChatJID, e.SenderJID)
			if err != nil || chat == "" {
				return err
			}
			return l.readIDs(chat, []string{e.MessageID})
		})
	case *events.HistorySync:
		s.change(func(l *ledger) error { return s.history(l, e.Data) })
	case *events.JoinedGroup, *events.GroupInfo:
		s.refreshGroups()
	}
}

func (s *service) connect() {
	if s.client.Store.ID == nil {
		qrs, err := s.client.GetQRChannel(s.ctx)
		if err != nil {
			s.status("pairError", "")
			return
		}
		go func() {
			for q := range qrs {
				if s.ctx.Err() != nil {
					return
				}
				switch q.Event {
				case whatsmeow.QRChannelEventCode:
					s.status("pairing", q.Code)
				case "success": // PairSuccess records the baseline before the first delivery.
				case "timeout":
					s.status("expired", "")
				case "err-client-outdated":
					s.status("outdated", "")
				default:
					s.status("pairError", "")
				}
			}
		}()
	}
	if err := s.client.ConnectContext(s.ctx); err != nil && s.ctx.Err() == nil {
		s.status("connectionError", "")
	}
}

func dbURI(dir, name string) string {
	u := url.URL{Scheme: "file", Path: filepath.Join(dir, name), RawQuery: "_foreign_keys=on&_busy_timeout=5000&_journal_mode=WAL"}
	return u.String()
}

func run(dir string) error {
	if !filepath.IsAbs(dir) {
		return errors.New("absolute data directory required")
	}
	if err := os.MkdirAll(dir, 0700); err != nil {
		return err
	}
	lock, err := os.OpenFile(filepath.Join(dir, "running.lock"), os.O_CREATE|os.O_RDWR, 0600)
	if err != nil {
		return err
	}
	defer lock.Close()
	if err = syscall.Flock(int(lock.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		return err
	}
	ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer cancel()
	container, err := sqlstore.New(ctx, "sqlite3", dbURI(dir, "device.sqlite"), nil)
	if err != nil {
		return err
	}
	defer container.Close()
	device, err := container.GetFirstDevice(ctx)
	if err != nil {
		return err
	}
	db, err := sql.Open("sqlite3", dbURI(dir, "indicator.sqlite"))
	if err != nil {
		return err
	}
	defer db.Close()
	db.SetMaxOpenConns(1)
	if _, err = db.Exec(schema); err != nil {
		return err
	}
	account := ""
	if device.ID != nil {
		account = device.GetJID().ToNonAD().String()
	}
	if err = inLedger(db, func(l *ledger) error { return l.account(account, time.Now().Unix(), false) }); err != nil {
		return err
	}
	store.SetOSInfo("BOES WhatsApp Pager", [3]uint32{0, 1, 8})
	client := whatsmeow.NewClient(device, nil)
	client.EmitAppStateEventsOnFullSync = true
	client.InitialAutoReconnect = device.ID != nil
	s := &service{accountEvents: accountEvents{ctx: ctx, client: client}, db: db, output: os.Stdout, view: snapshot{GroupsState: "idle"}}
	client.AddEventHandler(s.event)
	s.status("connecting", "")
	go s.connect()
	go func() {
		scanner := bufio.NewScanner(os.Stdin)
		for scanner.Scan() {
			var cmd struct {
				Action  string `json:"action"`
				Key     string `json:"key"`
				Enabled bool   `json:"enabled"`
			}
			if json.Unmarshal(scanner.Bytes(), &cmd) != nil {
				continue
			}
			switch cmd.Action {
			case "filter":
				s.change(func(l *ledger) error { return l.setRule(cmd.Key, cmd.Enabled, time.Now().Unix()) })
			case "groups":
				s.refreshGroups()
			case "clearAlerts":
				s.change((*ledger).clearAlerts)
			case "wake":
				if client.IsLoggedIn() && client.IsConnected() {
					client.ResetConnection()
				}
			}
		}
		cancel()
	}()
	<-ctx.Done()
	client.Disconnect()
	return nil
}

func main() {
	syscall.Umask(0077)
	dir := flag.String("data", "", "Private application support directory")
	flag.Parse()
	if err := run(*dir); err != nil {
		// Diagnostic payloads never contain WhatsApp identifiers, codes or message text.
		_ = json.NewEncoder(os.Stdout).Encode(snapshot{Status: "storageError", GroupsState: "idle", Filters: map[string]bool{}, Groups: []group{}})
		os.Exit(1)
	}
}
