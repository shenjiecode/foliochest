package server

import (
	"encoding/json"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"sync"
	"time"

	"github.com/shenjiecode/keyfolio/internal/fsutil"
	"github.com/shenjiecode/keyfolio/internal/platform"
	"github.com/shenjiecode/keyfolio/internal/vault"
)

const defaultInactivityLockDays = 30

type ServerSettings struct {
	InactivityLockDays int `json:"inactivity_lock_days"`
}

type idleState struct {
	mu           sync.Mutex
	settings     ServerSettings
	lastActivity time.Time
	now          func() time.Time
}

func loadIdle(dir string) (*idleState, error) {
	state := &idleState{
		settings:     ServerSettings{InactivityLockDays: defaultInactivityLockDays},
		now:          time.Now,
		lastActivity: time.Now(),
	}
	raw, err := os.ReadFile(filepath.Join(dir, "settings.json"))
	if os.IsNotExist(err) {
		return state, nil
	}
	if err != nil {
		return nil, err
	}
	if len(raw) > 4096 {
		return nil, errors.New("服务端锁定设置文件过大，请备份后检查 settings.json")
	}
	var disk struct {
		InactivityLockDays *int `json:"inactivity_lock_days"`
	}
	if err := json.Unmarshal(raw, &disk); err != nil {
		return nil, errors.New("服务端锁定设置损坏，请保留文件后检查 settings.json")
	}
	if disk.InactivityLockDays != nil {
		if !validInactivityDays(*disk.InactivityLockDays) {
			return nil, errors.New("服务端锁定设置损坏，请保留文件后检查 settings.json")
		}
		state.settings.InactivityLockDays = *disk.InactivityLockDays
	}
	return state, nil
}

func validInactivityDays(n int) bool { return n >= 0 && n <= 365 }

func (s *Server) inactivityDays() int {
	s.idle.mu.Lock()
	defer s.idle.mu.Unlock()
	return s.idle.settings.InactivityLockDays
}

func (s *Server) activity() {
	s.idle.mu.Lock()
	defer s.idle.mu.Unlock()
	s.idle.lastActivity = s.idle.now()
}

func (s *Server) ExpireIdle() {
	s.idle.mu.Lock()
	limit := time.Duration(s.idle.settings.InactivityLockDays) * 24 * time.Hour
	now := s.idle.now()
	elapsed := max(now.Sub(s.idle.lastActivity), now.Round(0).Sub(s.idle.lastActivity.Round(0)))
	expired := limit > 0 && elapsed >= limit
	s.idle.mu.Unlock()
	if expired && !s.Vault.Locked() {
		s.Access.Lock()
		s.setLockReason("长期未登录或使用，资料库已自动锁定，请重新输入主密码解锁。")
	}
}

func (s *Server) serveMaintenance(w http.ResponseWriter, r *http.Request) bool {
	switch r.URL.Path {
	case "/api/settings":
		if r.Method == "GET" {
			s.idle.mu.Lock()
			out := s.idle.settings
			last := s.idle.lastActivity
			s.idle.mu.Unlock()
			writeJSON(w, map[string]any{
				"inactivity_lock_days": out.InactivityLockDays,
				"last_activity":        last.UTC().Format(time.RFC3339),
			})
			return true
		}
		if !method(w, r, "POST") {
			return true
		}
		var in struct {
			InactivityLockDays int `json:"inactivity_lock_days"`
		}
		if !decode(w, r, &in) {
			return true
		}
		if !validInactivityDays(in.InactivityLockDays) {
			apiError(w, errors.New("不活跃自动锁定需为 0–365 天；0 表示关闭"), 400)
			return true
		}
		s.idle.mu.Lock()
		settings := ServerSettings{InactivityLockDays: in.InactivityLockDays}
		raw, _ := json.Marshal(settings)
		err := fsutil.WriteFile(filepath.Join(s.deviceDir, "settings.json"), raw)
		if err == nil {
			s.idle.settings = settings
			s.idle.lastActivity = s.idle.now()
		}
		last := s.idle.lastActivity
		s.idle.mu.Unlock()
		if err != nil {
			apiError(w, err, 500)
		} else {
			writeJSON(w, map[string]any{
				"inactivity_lock_days": settings.InactivityLockDays,
				"last_activity":        last.UTC().Format(time.RFC3339),
			})
		}
	case "/api/activity":
		if !method(w, r, "POST") {
			return true
		}
		s.activity()
		writeJSON(w, map[string]bool{"ok": true})
	case "/api/vault/upgrade":
		if !method(w, r, "POST") {
			return true
		}
		var in struct {
			Password     string `json:"password"`
			Confirmed    bool   `json:"confirmed"`
			TargetFormat int    `json:"target_format"`
		}
		if !decode(w, r, &in) {
			return true
		}
		if !in.Confirmed {
			apiError(w, errors.New("请先备份并确认升级为格式 3"), 400)
			return true
		}
		if in.TargetFormat != vault.FormatVersion {
			apiError(w, errors.New("升级目标格式已变化，请刷新网页后重新确认"), 409)
			return true
		}
		if s.Vault.Status().Format >= vault.FormatVersion {
			apiError(w, errors.New("资料库不需要升级"), 409)
			return true
		}
		if err := s.Vault.VerifyPassword(in.Password); err != nil {
			apiError(w, err, 400)
			return true
		}
		if err := s.Vault.UpgradeFormat(in.Password); err != nil {
			apiError(w, errors.New("格式升级未完成："+err.Error()), 409)
			return true
		}
		s.Access.Lock()
		writeJSON(w, map[string]any{"ok": true})
	case "/api/vault/password":
		if !method(w, r, "POST") {
			return true
		}
		var in struct {
			Current string `json:"current_password"`
			Next    string `json:"new_password"`
		}
		if !decode(w, r, &in) {
			return true
		}
		if err := vault.ValidatePassword(in.Next); err != nil {
			apiError(w, err, 400)
			return true
		}
		if in.Current == in.Next {
			apiError(w, errors.New("新主密码不能与当前主密码相同"), 400)
			return true
		}
		if err := s.Vault.VerifyPassword(in.Current); err != nil {
			apiError(w, err, 400)
			return true
		}
		if err := s.Vault.ChangePassword(in.Current, in.Next); err != nil {
			apiError(w, errors.New("主密码变更未完成："+err.Error()), 409)
			return true
		}
		s.Access.Lock()
		writeJSON(w, map[string]any{"ok": true})
	case "/api/entry/rename":
		if !method(w, r, "POST") {
			return true
		}
		var in vault.RenameChange
		if !decode(w, r, &in) {
			return true
		}
		out, err := s.Vault.Rename(in)
		if err != nil {
			apiError(w, err, 409)
		} else {
			s.activity()
			writeJSON(w, out)
		}
	case "/api/entry/delete":
		if !method(w, r, "POST") {
			return true
		}
		var in vault.DeleteChange
		if !decode(w, r, &in) {
			return true
		}
		out, err := s.Vault.Delete(in)
		if err != nil {
			apiError(w, err, 409)
		} else {
			s.activity()
			writeJSON(w, out)
		}
	case "/api/history":
		if !method(w, r, "GET") {
			return true
		}
		out, err := s.Vault.History(r.URL.Query().Get("key"))
		if err != nil {
			apiError(w, err, 409)
		} else {
			writeJSON(w, out)
		}
	case "/api/history/entry":
		if !method(w, r, "GET") {
			return true
		}
		out, err := s.Vault.HistoricalEntry(r.URL.Query().Get("key"), r.URL.Query().Get("revision"))
		if err != nil {
			apiError(w, err, 409)
		} else {
			writeJSON(w, out)
		}
	case "/api/history/restore":
		if !method(w, r, "POST") {
			return true
		}
		var in vault.RestoreChange
		if !decode(w, r, &in) {
			return true
		}
		out, err := s.Vault.Restore(in)
		if err != nil {
			apiError(w, err, 409)
		} else {
			s.activity()
			writeJSON(w, out)
		}
	case "/api/backup":
		if !method(w, r, "POST") {
			return true
		}
		out, err := s.Vault.Backup()
		if err != nil {
			apiError(w, err, 409)
			return true
		}
		s.activity()
		w.Header().Set("Content-Type", "application/zip")
		w.Header().Set("Content-Disposition", "attachment; filename=foliochest-backup-"+time.Now().UTC().Format("20060102-150405")+".zip")
		_, _ = w.Write(out)
	default:
		return false
	}
	return true
}

func (s *Server) restoreBackup(w http.ResponseWriter, r *http.Request) {
	if !method(w, r, "POST") {
		return
	}
	var in struct {
		Archive   []byte `json:"archive"`
		Directory string `json:"directory"`
		Password  string `json:"password"`
		Confirmed bool   `json:"confirmed"`
	}
	if !decodeLimit(w, r, &in, 90<<20) {
		return
	}
	defer clear(in.Archive)
	if !in.Confirmed {
		apiError(w, errors.New("请确认恢复本库备份"), 400)
		return
	}
	id := s.boundID()
	if s.hasBoundVault() && id == "" {
		apiError(w, errors.New("原库身份无法确认，请先恢复原位置的 vault.json 并重启"), 409)
		return
	}
	gen := s.Vault.Generation()
	if err := platform.SeparateDirectories(in.Directory, s.deviceDir); err != nil {
		apiError(w, err, 400)
		return
	}
	if err := vault.RestoreBackupForVault(in.Archive, in.Directory, in.Password, id); err != nil {
		apiError(w, err, 400)
		return
	}
	if id == "" {
		var err error
		id, err = vault.IdentityAt(in.Directory)
		if err != nil {
			apiError(w, err, 400)
			return
		}
	}
	if err := s.activateSingleVault(in.Directory, id, gen); err != nil {
		apiError(w, err, 409)
		return
	}
	writeJSON(w, map[string]bool{"ok": true})
}
