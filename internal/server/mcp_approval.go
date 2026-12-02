package server

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"
	"unicode"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/shenjiecode/keyfolio/internal/access"
	"github.com/shenjiecode/keyfolio/internal/platform"
	"github.com/shenjiecode/keyfolio/internal/vault"
)

// maxNativePromptBytes keeps the popup readable; zenity also caps its own
// message size. Exceeding it falls back to the full webpage review instead of
// truncating keys or scopes.
const maxNativePromptBytes = 4000

// nativeText keeps every requested key, scope and attachment name visible
// while preventing crafted newlines, line/paragraph separators or bidi
// control runes from forging or reordering lines in a native dialog.
func nativeText(s string) string {
	var b strings.Builder
	b.Grow(len(s))
	for _, r := range s {
		switch {
		case r == '\n':
			b.WriteString(`\n`)
		case r == '\r':
			b.WriteString(`\r`)
		case r == '\t':
			b.WriteByte(' ')
		case unicode.Is(unicode.Zl, r), unicode.Is(unicode.Zp, r),
			(r >= 0x202A && r <= 0x202E), (r >= 0x2066 && r <= 0x2069),
			r == 0x200E || r == 0x200F || r == 0x061C,
			unicode.IsControl(r):
			fmt.Fprintf(&b, "\\u%04X", r)
		default:
			b.WriteRune(r)
		}
	}
	return b.String()
}

func nativeReadScope(r vault.ReadSpec) string {
	var parts []string
	if r.IncludeValue {
		parts = append(parts, "正文")
	}
	if r.AllAttachments {
		parts = append(parts, "全部附件")
	} else if len(r.Attachments) > 0 {
		names := make([]string, len(r.Attachments))
		for i, name := range r.Attachments {
			names[i] = nativeText(name)
		}
		parts = append(parts, "附件 "+strings.Join(names, "、"))
	}
	switch {
	case len(parts) == 0:
		return "仅元数据，不读取正文或附件"
	case len(parts) == 1 && !r.IncludeValue:
		return "仅" + parts[0]
	default:
		return strings.Join(parts, "；")
	}
}

// Summarize which fields change without ever dumping raw secret bytes.
func nativeChangeSummary(c vault.Change) string {
	var parts []string
	if c.Value != nil {
		if *c.Value == "" {
			parts = append(parts, "清空正文")
		} else {
			parts = append(parts, fmt.Sprintf("修改正文（%d 字节）", len(*c.Value)))
		}
	}
	if c.Description != nil {
		parts = append(parts, "更新描述")
	}
	if c.Format != nil {
		parts = append(parts, "修改格式为 "+nativeText(*c.Format))
	}
	if c.Attachments != nil {
		if len(*c.Attachments) == 0 {
			parts = append(parts, "清空附件")
		} else {
			names := make([]string, len(*c.Attachments))
			for i, a := range *c.Attachments {
				names[i] = nativeText(a.Name)
			}
			parts = append(parts, fmt.Sprintf("替换附件（%d 个：%s）", len(names), strings.Join(names, "、")))
		}
	}
	if len(parts) == 0 {
		return "仅更新元数据"
	}
	return strings.Join(parts, "；")
}

// nativeApprovalPrompt builds the concise system popup text for one pending
// request. Every key stays visible; oversized or unsuitable requests fall
// back to the webpage (ok=false) rather than a truncated dialog.
func nativeApprovalPrompt(p access.Pending) (title, body string, ok bool) {
	var b strings.Builder
	switch p.Operation {
	case "read":
		if len(p.Reads) == 0 {
			return "", "", false
		}
		title = "资料匣 · 读取授权"
		if len(p.Reads) == 1 {
			fmt.Fprintf(&b, "允许 AI（%s）读取：\n", nativeText(p.ClientName))
		} else {
			fmt.Fprintf(&b, "允许 AI（%s）读取 %d 项：\n", nativeText(p.ClientName), len(p.Reads))
		}
		for _, r := range p.Reads {
			fmt.Fprintf(&b, "• %s：%s\n", nativeText(r.Key), nativeReadScope(r))
		}
		b.WriteString("\n仅本次生效。")
	case "replace":
		if len(p.Changes) == 0 {
			return "", "", false
		}
		title = "资料匣 · 修改授权"
		if len(p.Changes) == 1 {
			fmt.Fprintf(&b, "允许 AI（%s）修改：\n", nativeText(p.ClientName))
		} else {
			fmt.Fprintf(&b, "允许 AI（%s）修改 %d 项：\n", nativeText(p.ClientName), len(p.Changes))
		}
		for _, c := range p.Changes {
			fmt.Fprintf(&b, "• %s：%s\n", nativeText(c.Key), nativeChangeSummary(c))
		}
		b.WriteString("\n可在历史记录中回退旧版本。")
	default:
		return "", "", false
	}
	body = b.String()
	if body == "" || len(body) > maxNativePromptBytes {
		return "", "", false
	}
	return title, body, true
}

// promptNativeApproval shows one local system dialog for a pending request.
// Only invoked in "native" approval mode; it never uses MCP elicitation.
func (s *Server) promptNativeApproval(ctx context.Context, client Client, out access.Result) (access.Result, error) {
	pending, err := s.Access.Preview(client.ID, out.RequestID)
	if err != nil {
		// The request was decided, expired or revoked in the meantime.
		return s.Access.Result(client.ID, out.RequestID)
	}
	title, body, ok := nativeApprovalPrompt(pending)
	if !ok {
		out.Message = "当前请求不适合系统弹窗审阅，请在本地网页详细审阅并批准本次请求。"
		return out, nil
	}
	// A nil prompt func (e.g. tests or platform stubs) means no system popup
	// is available; fall back to the webpage instead of panicking later.
	if s.promptApproval == nil {
		out.Message = "系统弹窗不可用，请在本地网页审阅并批准本次请求，再查询结果。"
		return out, nil
	}
	return s.waitForNativeApproval(ctx, client.ID, out, title, body)
}

func (s *Server) waitForNativeApproval(ctx context.Context, clientID string, out access.Result, title, body string) (access.Result, error) {
	return s.waitForNativeApprovalWithin(ctx, clientID, out, title, body, 2*time.Minute)
}

// waitForNativeApprovalWithin serializes system popups through approvalSlot.
// While queued behind another dialog the loop keeps polling, so a webpage
// decision, lock or timeout takes effect without waiting for the slot. Once
// the dialog opens, a watchdog polls the shared decision and closes the dialog
// context promptly, so a late popup outcome can never overwrite the webpage.
func (s *Server) waitForNativeApprovalWithin(ctx context.Context, clientID string, out access.Result, title, body string, timeout time.Duration) (access.Result, error) {
	wait, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	ticker := time.NewTicker(100 * time.Millisecond)
	defer ticker.Stop()
	finish := func() (access.Result, error) { return s.Access.Result(clientID, out.RequestID) }
	stop := func() (access.Result, error) {
		if err := s.Access.CancelWaiting(clientID, out.RequestID, errors.Is(wait.Err(), context.DeadlineExceeded)); err != nil {
			return access.Result{}, err
		}
		// A cancelled outer call cannot safely deliver/consume an already approved result.
		if ctx.Err() != nil {
			return access.Result{}, ctx.Err()
		}
		return finish()
	}
	for {
		select {
		case <-wait.Done():
			return stop()
		case <-ticker.C:
			state, err := s.Access.Status(clientID, out.RequestID)
			if err != nil {
				return access.Result{}, err
			}
			if state != "pending" {
				return finish()
			}
		case s.approvalSlot <- struct{}{}:
			// Always release the slot even on panic.
			decision, perr, early, earlyRes, earlyErr := func() (platform.ApprovalDecision, error, bool, access.Result, error) {
				defer func() { <-s.approvalSlot }()
				// Re-check after acquiring: the webpage may have decided while queued.
				state, err := s.Access.Status(clientID, out.RequestID)
				if err != nil {
					return platform.ApprovalDenied, nil, true, access.Result{}, err
				}
				if state != "pending" {
					res, ferr := finish()
					return platform.ApprovalDenied, nil, true, res, ferr
				}
				// The dialog owns its child context: the watchdog (or the wait
				// timeout) closes it without touching wait itself, so the outcome
				// handling below can still tell the two apart.
				dialog, dialogCancel := context.WithCancel(wait)
				watchdogDone := make(chan struct{})
				go func() {
					defer close(watchdogDone)
					poll := time.NewTicker(100 * time.Millisecond)
					defer poll.Stop()
					for {
						select {
						case <-dialog.Done():
							return
						case <-poll.C:
							state, err := s.Access.Status(clientID, out.RequestID)
							if err != nil || state != "pending" {
								dialogCancel()
								return
							}
						}
					}
				}()
				defer func() {
					dialogCancel()
					<-watchdogDone
				}()
				d, err := s.promptApproval(dialog, title, body)
				return d, err, false, access.Result{}, nil
			}()
			if early {
				return earlyRes, earlyErr
			}
			if wait.Err() != nil {
				// Timeout or outer cancel/lock: a dialog resolved by cancellation
				// has no authority to grant.
				return stop()
			}
			if perr != nil {
				// Closed by the watchdog (webpage decided, locked, revoked) or a
				// genuinely unavailable popup: never deny implicitly.
				state, err := s.Access.Status(clientID, out.RequestID)
				if err != nil {
					return access.Result{}, err
				}
				if state != "pending" {
					return finish()
				}
				out.Message = "系统弹窗不可用，请在本地网页审阅并批准本次请求，再查询结果。"
				return out, nil
			}
			// Decide is atomic; an earlier webpage decision cannot be overwritten.
			if err := s.Access.Decide(out.RequestID, decision == platform.ApprovalGranted); err != nil {
				state, statusErr := s.Access.Status(clientID, out.RequestID)
				if statusErr != nil || state == "pending" {
					return access.Result{}, err
				}
			}
			return finish()
		}
	}
}

// Keep every requested read scope visible. Never truncate an approvable prompt.
// This verbose form is for harness elicitation and webpage review; native
// system popups use the compact builders in nativeApprovalPrompt below.
func approvalMessage(p access.Pending) (string, bool) {
	if p.Operation != "read" || len(p.Reads) == 0 {
		return "", false
	}
	var b strings.Builder
	fmt.Fprintf(&b, "资料匣：允许以下 %d 项读取吗？\n接收方：当前 AI 客户端（%q）\n", len(p.Reads), p.ClientName)
	for _, r := range p.Reads {
		fmt.Fprintf(&b, "\n资料：%q\n范围：", r.Key)
		if r.IncludeValue {
			b.WriteString("正文")
		} else {
			b.WriteString("不读取正文")
		}
		if r.AllAttachments {
			b.WriteString("；全部附件")
		} else if len(r.Attachments) == 0 {
			b.WriteString("；不含附件")
		} else {
			b.WriteString("；附件：")
			for i, name := range r.Attachments {
				if i > 0 {
					b.WriteString("、")
				}
				fmt.Fprintf(&b, "%q", name)
			}
		}
		b.WriteByte('\n')
	}
	fmt.Fprintf(&b, "\n批准后，以上正文和附件明文将交给当前 AI 客户端。\n仅限本次请求，不改变长期权限。\n请求有效至：%s；本次弹窗最多等待两分钟，客户端可能更早超时。", p.ExpiresAt.Format(time.RFC3339))
	return b.String(), b.Len() <= 12000
}

// Watch the shared decision without consuming it; whichever UI finishes first wins.
// Cancelling Elicit requests closure of the client prompt (client UI support required).
func (s *Server) waitForApproval(ctx context.Context, clientID string, out access.Result, elicit func(context.Context) (*mcp.ElicitResult, error)) (access.Result, error) {
	return s.waitForApprovalWithin(ctx, clientID, out, elicit, 2*time.Minute)
}

func (s *Server) waitForApprovalWithin(ctx context.Context, clientID string, out access.Result, elicit func(context.Context) (*mcp.ElicitResult, error), timeout time.Duration) (access.Result, error) {
	wait, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	type response struct {
		answer *mcp.ElicitResult
		err    error
	}
	replies := make(chan response, 1)
	go func() { answer, err := elicit(wait); replies <- response{answer, err} }()
	ticker := time.NewTicker(100 * time.Millisecond)
	defer ticker.Stop()
	finish := func() (access.Result, error) { return s.Access.Result(clientID, out.RequestID) }
	stop := func() (access.Result, error) {
		if err := s.Access.CancelWaiting(clientID, out.RequestID, errors.Is(wait.Err(), context.DeadlineExceeded)); err != nil {
			return access.Result{}, err
		}
		// A cancelled outer call cannot safely deliver/consume an already approved result.
		if ctx.Err() != nil {
			return access.Result{}, ctx.Err()
		}
		return finish()
	}
	for {
		select {
		case <-wait.Done():
			return stop()
		case <-ticker.C:
			state, err := s.Access.Status(clientID, out.RequestID)
			if err != nil {
				return access.Result{}, err
			}
			if state != "pending" {
				return finish()
			}
		case r := <-replies:
			if wait.Err() != nil {
				return stop()
			}
			if r.err != nil {
				state, err := s.Access.Status(clientID, out.RequestID)
				if err != nil {
					return access.Result{}, err
				}
				if state != "pending" {
					return finish()
				}
				out.Message = "客户端未完成原生审批；请求仍待处理，请在本地网页审阅并批准，再查询结果。"
				return out, nil
			}
			if r.answer == nil || r.answer.Action == "cancel" {
				if err := s.Access.CancelWaiting(clientID, out.RequestID, false); err != nil {
					return access.Result{}, err
				}
			} else {
				accept := r.answer.Action == "accept" && r.answer.Content["approve"] == true
				// Decide is atomic; an earlier webpage decision cannot be overwritten.
				if err := s.Access.Decide(out.RequestID, accept); err != nil {
					state, statusErr := s.Access.Status(clientID, out.RequestID)
					if statusErr != nil || state == "pending" {
						return access.Result{}, err
					}
				}
			}
			return finish()
		}
	}
}
