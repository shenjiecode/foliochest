package access

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"sync"
	"time"

	"github.com/shenjiecode/keyfolio/internal/vault"
)

const requestTTL = 5 * time.Minute

type Result struct {
	RequestID   string             `json:"request_id,omitempty"`
	State       string             `json:"state"`
	ApprovalURL string             `json:"approval_url,omitempty"`
	Reads       []vault.ReadResult `json:"reads,omitempty"`
	Changes     []vault.Summary    `json:"changes,omitempty"`
	Message     string             `json:"message,omitempty"`
}
type Pending struct {
	ID            string                `json:"id"`
	ClientID      string                `json:"client_id"`
	ClientName    string                `json:"client_name"`
	Operation     string                `json:"operation"`
	Reads         []vault.ReadSpec      `json:"reads,omitempty"`
	Changes       []vault.Change        `json:"changes,omitempty"`
	Creates       []vault.CreateEntry   `json:"creates,omitempty"`
	Deletes       []vault.DeleteRequest `json:"deletes,omitempty"`
	NewGroups     []string              `json:"new_groups,omitempty"`
	CreatedAt     time.Time             `json:"created_at"`
	ExpiresAt     time.Time             `json:"expires_at"`
	State         string                `json:"state"`
	generation    uint64
	result        Result
	bufferedBytes int
	done          chan struct{}
}
type Service struct {
	mu          sync.Mutex
	Vault       *vault.Vault
	requests    map[string]*Pending
	approvalURL string
	now         func() time.Time
	onDecide    func(requestID, state string)
}

func New(v *vault.Vault, baseURL string) *Service {
	return &Service{Vault: v, requests: map[string]*Pending{}, approvalURL: baseURL + "/#approvals", now: time.Now}
}
func (s *Service) SetOnDecide(fn func(requestID, state string)) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.onDecide = fn
}
func ID() string {
	b := make([]byte, 24)
	if _, err := rand.Read(b); err != nil {
		panic(err)
	}
	return hex.EncodeToString(b)
}
func clone[T any](in T) T {
	b, _ := json.Marshal(in)
	var out T
	_ = json.Unmarshal(b, &out)
	return out
}
func (p *Pending) signalDone() {
	if p.done == nil {
		return
	}
	select {
	case <-p.done:
	default:
		close(p.done)
	}
}
func (s *Service) expire() {
	now := s.now()
	var expiredIDs []string
	for id, p := range s.requests {
		overdue := max(now.Sub(p.ExpiresAt), now.Round(0).Sub(p.ExpiresAt.Round(0)))
		if overdue > 0 || p.generation != s.Vault.Generation() {
			wasPending := p.State == "pending"
			p.State = "expired"
			p.Reads = nil
			p.Changes = nil
			p.Creates = nil
			p.Deletes = nil
			p.NewGroups = nil
			p.result = Result{RequestID: id, State: "expired", Message: "请求已过期或资料库解锁会话已变化"}
			p.bufferedBytes = 0
			p.signalDone()
			if wasPending {
				expiredIDs = append(expiredIDs, id)
			}
		}
		if overdue > requestTTL {
			delete(s.requests, id)
		}
	}
	cb := s.onDecide
	if cb != nil && len(expiredIDs) > 0 {
		for _, id := range expiredIDs {
			go cb(id, "expired")
		}
	}
}
func (s *Service) enqueue(clientID, clientName, op string, reads []vault.ReadSpec, changes []vault.Change, creates []vault.CreateEntry, deletes []vault.DeleteRequest, newGroups []string) (Result, error) {
	s.expire()
	if len(s.requests) >= 32 {
		return Result{}, errors.New("待处理请求过多，请稍后重试")
	}
	encoded, _ := json.Marshal(map[string]any{"reads": reads, "changes": changes, "creates": creates, "deletes": deletes})
	if s.buffered()+len(encoded) > 32<<20 {
		return Result{}, errors.New("审批缓冲区已满，请先处理现有请求")
	}
	p := &Pending{
		ID:            ID(),
		ClientID:      clientID,
		ClientName:    clientName,
		Operation:     op,
		Reads:         clone(reads),
		Changes:       clone(changes),
		Creates:       clone(creates),
		Deletes:       clone(deletes),
		NewGroups:     clone(newGroups),
		CreatedAt:     s.now(),
		ExpiresAt:     s.now().Add(requestTTL),
		State:         "pending",
		generation:    s.Vault.Generation(),
		bufferedBytes: len(encoded),
		done:          make(chan struct{}),
	}
	s.requests[p.ID] = p
	return Result{RequestID: p.ID, State: "pending", ApprovalURL: s.approvalURL, Message: "请在飞书通知或资料匣网页批准本次请求，再查询结果。"}, nil
}
func (s *Service) Read(clientID, clientName string, reads []vault.ReadSpec) (Result, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	pinned, needs, err := s.Vault.PrepareReads(reads)
	if err != nil {
		return Result{}, err
	}
	if needs {
		return s.enqueue(clientID, clientName, "read", pinned, nil, nil, nil, nil)
	}
	out, err := s.Vault.ReadMany(pinned, false)
	return Result{State: "complete", Reads: out}, err
}
func (s *Service) Replace(clientID, clientName string, changes []vault.Change) (Result, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	needs, err := s.Vault.CheckChanges(changes, false)
	if err != nil {
		return Result{}, err
	}
	if needs {
		return s.enqueue(clientID, clientName, "replace", nil, changes, nil, nil, nil)
	}
	out, err := s.Vault.Commit(changes, false, false)
	return Result{State: "complete", Changes: out}, err
}

// Create always enqueues a draft creation request for human approval.
func (s *Service) Create(clientID, clientName string, creates []vault.CreateEntry) (Result, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	newGroups, err := s.Vault.CheckCreates(creates)
	if err != nil {
		return Result{}, err
	}
	return s.enqueue(clientID, clientName, "create", nil, nil, creates, nil, newGroups)
}

// Delete always enqueues a deletion request for human approval.
func (s *Service) Delete(clientID, clientName string, deletes []vault.DeleteRequest) (Result, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.Vault.CheckDeletes(deletes, false); err != nil {
		return Result{}, err
	}
	return s.enqueue(clientID, clientName, "delete", nil, nil, nil, deletes, nil)
}

// Decide is called only by an authenticated human UI, verified webhook callback, or trusted elicitation response.
func (s *Service) Decide(id string, accept bool) error {
	s.mu.Lock()
	s.expire()
	p, ok := s.requests[id]
	if !ok {
		s.mu.Unlock()
		return errors.New("请求不存在")
	}
	if p.State != "pending" {
		s.mu.Unlock()
		return errors.New("请求已处理或过期")
	}
	cb := s.onDecide
	if !accept {
		p.State = "denied"
		p.result = Result{RequestID: id, State: "denied", Message: "用户拒绝本次操作"}
		p.Reads = nil
		p.Changes = nil
		p.Creates = nil
		p.Deletes = nil
		p.NewGroups = nil
		p.bufferedBytes = 0
		p.signalDone()
		s.mu.Unlock()
		if cb != nil {
			go cb(id, "denied")
		}
		return nil
	}
	result := Result{RequestID: id, State: "complete"}
	var err error
	switch p.Operation {
	case "read":
		result.Reads, err = s.Vault.ReadMany(p.Reads, true)
	case "replace":
		result.Changes, err = s.Vault.Commit(p.Changes, false, true)
	case "create":
		result.Changes, err = s.Vault.CommitCreates(p.Creates)
	case "delete":
		result.Changes, err = s.Vault.CommitDeletes(p.Deletes, false)
	default:
		err = errors.New("未知操作类型")
	}
	if err == nil && len(result.Reads) > 0 {
		encoded, _ := json.Marshal(result.Reads)
		if s.buffered()-p.bufferedBytes+len(encoded) > 32<<20 {
			err = errors.New("结果缓冲区已满，请稍后重新请求")
		} else {
			p.bufferedBytes = len(encoded)
		}
	} else {
		p.bufferedBytes = 0
	}
	if err != nil {
		result = Result{RequestID: id, State: "failed", Message: err.Error()}
		p.bufferedBytes = 0
	}
	p.State = result.State
	p.result = result
	p.Reads = nil
	p.Changes = nil
	p.Creates = nil
	p.Deletes = nil
	p.NewGroups = nil
	p.signalDone()
	finalState := p.State
	s.mu.Unlock()
	if cb != nil {
		go cb(id, finalState)
	}
	return err
}

// WaitForDecision blocks until the pending request leaves "pending" or ctx finishes.
func (s *Service) WaitForDecision(ctx context.Context, clientID, id string) (string, error) {
	s.mu.Lock()
	s.expire()
	p, ok := s.requests[id]
	if !ok || p.ClientID != clientID {
		s.mu.Unlock()
		return "", errors.New("请求不存在")
	}
	if p.State != "pending" {
		st := p.State
		s.mu.Unlock()
		return st, nil
	}
	done := p.done
	s.mu.Unlock()

	select {
	case <-done:
		return s.Status(clientID, id)
	case <-ctx.Done():
		return s.Status(clientID, id)
	}
}

func (s *Service) Result(clientID, id string) (Result, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.expire()
	p, ok := s.requests[id]
	if !ok || p.ClientID != clientID {
		return Result{}, errors.New("请求不存在")
	}
	if p.State == "pending" {
		return Result{RequestID: id, State: "pending", ApprovalURL: s.approvalURL}, nil
	}
	if p.State == "consumed" {
		return Result{RequestID: id, State: "consumed", Message: "结果已领取，读取内容需要重新请求"}, nil
	}
	if s.Vault.Locked() {
		return Result{}, vault.ErrLocked
	}
	// Recheck pinned metadata before releasing already-approved read results.
	if p.State == "complete" && len(p.result.Reads) > 0 {
		specs := make([]vault.ReadSpec, len(p.result.Reads))
		for i, r := range p.result.Reads {
			specs[i] = vault.ReadSpec{Key: r.Key, Revision: r.Revision, IncludeValue: true}
		}
		if _, _, err := s.Vault.PrepareReads(specs); err != nil {
			p.result = Result{RequestID: id, State: "failed", Message: err.Error()}
			p.State = "failed"
		}
	}
	out := p.result
	p.result = Result{}
	p.bufferedBytes = 0
	p.State = "consumed"
	return out, nil
}
func (s *Service) Pending() []Pending {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.expire()
	out := []Pending{}
	for _, p := range s.requests {
		if p.State == "pending" {
			out = append(out, clone(*p))
		}
	}
	return out
}

// Status observes completion without consuming a result or exposing its contents.
func (s *Service) Status(clientID, id string) (string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.expire()
	p, ok := s.requests[id]
	if !ok || p.ClientID != clientID {
		return "", errors.New("请求不存在")
	}
	return p.State, nil
}

// CancelWaiting never overwrites a decision already made in another approval UI.
func (s *Service) CancelWaiting(clientID, id string, timedOut bool) error {
	s.mu.Lock()
	s.expire()
	p, ok := s.requests[id]
	if !ok || p.ClientID != clientID {
		s.mu.Unlock()
		return errors.New("请求不存在")
	}
	if p.State != "pending" {
		s.mu.Unlock()
		return nil
	}
	state, message := "cancelled", "审批已取消；未授权本次操作"
	if timedOut {
		state, message = "timed_out", "审批等待超时；未授权本次操作，请重新发起请求"
	}
	p.State = state
	p.result = Result{RequestID: id, State: state, Message: message}
	p.Reads, p.Changes, p.Creates, p.Deletes, p.NewGroups = nil, nil, nil, nil, nil
	p.bufferedBytes = 0
	p.signalDone()
	cb := s.onDecide
	s.mu.Unlock()
	if cb != nil {
		go cb(id, state)
	}
	return nil
}

func (s *Service) Preview(clientID, id string) (Pending, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.expire()
	p, ok := s.requests[id]
	if !ok || p.ClientID != clientID || p.State != "pending" {
		return Pending{}, errors.New("请求不存在或已处理")
	}
	return clone(*p), nil
}
func (s *Service) RevokeClient(clientID string) {
	s.mu.Lock()
	var revoked []string
	for _, p := range s.requests {
		if p.ClientID == clientID {
			wasPending := p.State == "pending"
			p.State = "denied"
			p.Reads = nil
			p.Changes = nil
			p.Creates = nil
			p.Deletes = nil
			p.NewGroups = nil
			p.result = Result{RequestID: p.ID, State: "denied", Message: "客户端接入已撤销"}
			p.bufferedBytes = 0
			p.signalDone()
			if wasPending {
				revoked = append(revoked, p.ID)
			}
		}
	}
	cb := s.onDecide
	s.mu.Unlock()
	if cb != nil {
		for _, id := range revoked {
			go cb(id, "denied")
		}
	}
}
func (s *Service) buffered() int {
	total := 0
	for _, p := range s.requests {
		total += p.bufferedBytes
	}
	return total
}
func (s *Service) Sweep() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.expire()
}
func (s *Service) Lock() {
	s.mu.Lock()
	var locked []string
	for id, p := range s.requests {
		if p.State == "pending" {
			locked = append(locked, id)
		}
		p.signalDone()
	}
	s.Vault.Lock()
	s.requests = map[string]*Pending{}
	cb := s.onDecide
	s.mu.Unlock()
	if cb != nil {
		for _, id := range locked {
			go cb(id, "expired")
		}
	}
}
