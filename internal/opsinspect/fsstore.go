package opsinspect

import (
	"bufio"
	"crypto/sha1"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"time"

	"github.com/Tencent/WeKnora/internal/types"
)

var unsafePathRe = regexp.MustCompile(`[<>:"/\\|?*\x00-\x1f]+`)

// SafeSlug sanitizes a project name or ticket ID for safe single-segment directory naming.
func SafeSlug(raw string) string {
	s := strings.TrimSpace(raw)
	s = unsafePathRe.ReplaceAllString(s, "_")
	s = strings.Trim(s, ". _-")
	if s == "" || s == "." || s == ".." {
		return ""
	}
	runes := []rune(s)
	if len(runes) > 64 {
		h := sha1.Sum([]byte(s))
		s = string(runes[:48]) + "_" + hex.EncodeToString(h[:4])
	}
	return s
}

// ProjectFileMeta is stored in <root>/<project>/project.json.
type ProjectFileMeta struct {
	ProjectName string `json:"project_name"`
	Slug        string `json:"slug"`
	CreatedAt   string `json:"created_at"`
	UpdatedAt   string `json:"updated_at"`
}

// TicketSessionLink tracks WeCom and Web sessions associated with one ticket workspace.
type TicketSessionLink struct {
	SessionID string `json:"session_id"`
	UserID    string `json:"user_id,omitempty"`
	AgentID   string `json:"agent_id,omitempty"`
	BotRole   string `json:"bot_role,omitempty"` // qa_only | remote_debug
	Source    string `json:"source"`             // wecom | web
	UpdatedAt string `json:"updated_at"`
}

// IncidentFileSnapshot is stored in <root>/<project>/<ticket>/incident.json.
// SSH passwords are NEVER written to this file.
type IncidentFileSnapshot struct {
	TenantID         uint64                     `json:"tenant_id"`
	ChatID           string                     `json:"chat_id"`
	ProjectName      string                     `json:"project_name"`
	TicketNo         string                     `json:"ticket_no"`
	GroupName        string                     `json:"group_name,omitempty"`
	ONES             ONESInfo                   `json:"ones"`
	Endpoint         string                     `json:"endpoint,omitempty"`
	AccessViaNPC     bool                       `json:"access_via_npc,omitempty"`
	DeployMode       string                     `json:"deploy_mode,omitempty"`
	Modules          []string                   `json:"modules,omitempty"`
	DeviceOrPoint    string                     `json:"device_or_point,omitempty"`
	Problem          string                     `json:"problem,omitempty"`
	Requirement      string                     `json:"requirement,omitempty"`
	ExtraNotes       []string                   `json:"extra_notes,omitempty"`
	LastCommands     []string                   `json:"last_commands,omitempty"`
	RoundCount       int                        `json:"round_count"`
	WorkspaceRelPath string                     `json:"workspace_rel_path"`
	SessionLinks     []TicketSessionLink        `json:"session_links,omitempty"`
	LastConfigSHA256 string                     `json:"last_config_sha256,omitempty"`
	LastPromptSHA256 string                     `json:"last_prompt_sha256,omitempty"`
	LastConfigRefs   *types.EffectiveConfigRefs `json:"last_config_refs,omitempty"`
	UpdatedAt        string                     `json:"updated_at"`
}

// FSStore persists ticket interactions locally under <root>/<project>/<ticket_no>/.
type FSStore struct {
	mu   sync.Mutex
	root string
}

// NewFSStore initializes the local directory persistence store.
func NewFSStore(root string) (*FSStore, error) {
	cleaned := filepath.Clean(strings.TrimSpace(root))
	if cleaned == "" || cleaned == "." {
		cleaned = filepath.Clean("./data/ops-workspaces")
	}
	if err := os.MkdirAll(cleaned, 0o755); err != nil {
		return nil, fmt.Errorf("create ops workspace root: %w", err)
	}
	return &FSStore{root: cleaned}, nil
}

// Root returns the configured workspace root directory.
func (s *FSStore) Root() string {
	if s == nil {
		return ""
	}
	return s.root
}

// ResolveTicketDir resolves and validates <root>/<SafeSlug(project)>/<SafeSlug(ticket)>.
func (s *FSStore) ResolveTicketDir(projectName, ticketNo string) (absDir, relPath string, err error) {
	if s == nil || s.root == "" {
		return "", "", errors.New("ops workspace store not configured")
	}
	projSlug := SafeSlug(projectName)
	ticketSlug := SafeSlug(ticketNo)
	if projSlug == "" || ticketSlug == "" {
		return "", "", errors.New("project name and ticket number are both required for local persistence")
	}
	relPath = filepath.ToSlash(filepath.Join(projSlug, ticketSlug))
	absDir = filepath.Clean(filepath.Join(s.root, projSlug, ticketSlug))
	absRoot, err := filepath.Abs(s.root)
	if err != nil {
		return "", "", err
	}
	absTarget, err := filepath.Abs(absDir)
	if err != nil {
		return "", "", err
	}
	if !strings.HasPrefix(absTarget, absRoot+string(filepath.Separator)) {
		return "", "", errors.New("resolved ticket directory escapes workspace root")
	}
	return absTarget, relPath, nil
}

// EnsureTicketDir creates <root>/<project>/<ticket>/{reports,audits} and writes project.json & incident.json.
func (s *FSStore) EnsureTicketDir(ctx *OpsIncidentContext) (string, string, error) {
	return s.EnsureTicketDirWithSnapshot(ctx, "", "", nil)
}

// EnsureTicketDirWithSnapshot creates/updates the ticket directory and optionally stamps
// the turn's EffectiveConfigSnapshot hashes & refs onto incident.json.
func (s *FSStore) EnsureTicketDirWithSnapshot(
	ctx *OpsIncidentContext,
	configSHA256, promptSHA256 string,
	configRefs *types.EffectiveConfigRefs,
) (string, string, error) {
	if ctx == nil {
		return "", "", errors.New("nil incident context")
	}
	s.mu.Lock()
	defer s.mu.Unlock()

	projKey, sessKey := ctx.WorkspaceDirKeys()
	absDir, relPath, err := s.ResolveTicketDir(projKey, sessKey)
	if err != nil {
		return "", "", err
	}
	for _, sub := range []string{"reports", "audits"} {
		if err := os.MkdirAll(filepath.Join(absDir, sub), 0o755); err != nil {
			return "", "", err
		}
	}

	projDir := filepath.Dir(absDir)
	projMetaPath := filepath.Join(projDir, "project.json")
	now := time.Now().UTC().Format(time.RFC3339)
	projMeta := ProjectFileMeta{
		ProjectName: ctx.ProjectName,
		Slug:        filepath.Base(projDir),
		CreatedAt:   now,
		UpdatedAt:   now,
	}
	if raw, err := os.ReadFile(projMetaPath); err == nil {
		var existing ProjectFileMeta
		if json.Unmarshal(raw, &existing) == nil && existing.CreatedAt != "" {
			projMeta.CreatedAt = existing.CreatedAt
		}
	}
	_ = writeJSONAtomic(projMetaPath, projMeta)

	incPath := filepath.Join(absDir, "incident.json")
	var existingLinks []TicketSessionLink
	var prevConfigSHA, prevPromptSHA string
	var prevConfigRefs *types.EffectiveConfigRefs
	if raw, err := os.ReadFile(incPath); err == nil {
		var prev IncidentFileSnapshot
		if json.Unmarshal(raw, &prev) == nil {
			existingLinks = prev.SessionLinks
			prevConfigSHA = prev.LastConfigSHA256
			prevPromptSHA = prev.LastPromptSHA256
			prevConfigRefs = prev.LastConfigRefs
		}
	}
	effectiveConfigSHA := strings.TrimSpace(configSHA256)
	if effectiveConfigSHA == "" {
		effectiveConfigSHA = prevConfigSHA
	}
	effectivePromptSHA := strings.TrimSpace(promptSHA256)
	if effectivePromptSHA == "" {
		effectivePromptSHA = prevPromptSHA
	}
	effectiveRefs := configRefs
	if effectiveRefs == nil {
		effectiveRefs = prevConfigRefs
	}

	snap := IncidentFileSnapshot{
		TenantID:         ctx.TenantID,
		ChatID:           ctx.ChatID,
		ProjectName:      ctx.ProjectName,
		TicketNo:         ctx.TicketNo,
		GroupName:        ctx.ONES.GroupName,
		ONES:             ctx.ONES,
		Endpoint:         ctx.Endpoint,
		AccessViaNPC:     ctx.AccessViaNPC,
		DeployMode:       ctx.DeployMode,
		Modules:          ctx.Modules,
		DeviceOrPoint:    ctx.DeviceOrPoint,
		Problem:          ctx.Problem,
		Requirement:      ctx.Requirement,
		ExtraNotes:       ctx.ExtraNotes,
		LastCommands:     ctx.LastCommands,
		RoundCount:       ctx.RoundCount,
		WorkspaceRelPath: relPath,
		SessionLinks:     existingLinks,
		LastConfigSHA256: effectiveConfigSHA,
		LastPromptSHA256: effectivePromptSHA,
		LastConfigRefs:   effectiveRefs,
		UpdatedAt:        now,
	}
	if err := writeJSONAtomic(incPath, snap); err != nil {
		return "", "", err
	}
	return absDir, relPath, nil
}

// AppendMessage appends a redacted message record into <project>/<ticket>/messages.jsonl.
func (s *FSStore) AppendMessage(projectName, ticketNo string, rec MessageRecord) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	absDir, _, err := s.ResolveTicketDir(projectName, ticketNo)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(absDir, 0o755); err != nil {
		return err
	}
	if rec.Timestamp == "" {
		rec.Timestamp = time.Now().UTC().Format(time.RFC3339)
	}
	rec.Content = RedactInlineCredentials(rec.Content)
	return appendJSONLine(filepath.Join(absDir, "messages.jsonl"), rec)
}

// AppendAudit appends one read-only SSH audit entry into <project>/<ticket>/audits/audit_<trace>.jsonl.
func (s *FSStore) AppendAudit(projectName, ticketNo, traceID string, rec AuditRecord) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	absDir, _, err := s.ResolveTicketDir(projectName, ticketNo)
	if err != nil {
		return err
	}
	auditsDir := filepath.Join(absDir, "audits")
	if err := os.MkdirAll(auditsDir, 0o755); err != nil {
		return err
	}
	if rec.Timestamp == "" {
		rec.Timestamp = time.Now().UTC().Format(time.RFC3339)
	}
	slug := SafeSlug(traceID)
	if slug == "" {
		slug = "trace"
	}
	return appendJSONLine(filepath.Join(auditsDir, fmt.Sprintf("audit_%s.jsonl", slug)), rec)
}

// ReadAuditCount counts non-preflight, non-blocked SSH calls recorded for traceID.
func (s *FSStore) ReadAuditCount(projectName, ticketNo, traceID string) int {
	s.mu.Lock()
	defer s.mu.Unlock()
	absDir, _, err := s.ResolveTicketDir(projectName, ticketNo)
	if err != nil {
		return 0
	}
	slug := SafeSlug(traceID)
	if slug == "" {
		slug = "trace"
	}
	records := readAuditRecords(filepath.Join(absDir, "audits", fmt.Sprintf("audit_%s.jsonl", slug)))
	count := 0
	for _, r := range records {
		if r.Status != "BLOCKED" && r.Status != "PREFLIGHT" {
			count++
		}
	}
	return count
}

// ReadAuditRecords returns all audit entries for traceID.
func (s *FSStore) ReadAuditRecords(projectName, ticketNo, traceID string) []AuditRecord {
	s.mu.Lock()
	defer s.mu.Unlock()
	absDir, _, err := s.ResolveTicketDir(projectName, ticketNo)
	if err != nil {
		return nil
	}
	slug := SafeSlug(traceID)
	if slug == "" {
		slug = "trace"
	}
	return readAuditRecords(filepath.Join(absDir, "audits", fmt.Sprintf("audit_%s.jsonl", slug)))
}

// SaveReport persists a full troubleshooting report to reports/round_XX_<trace>.md and reports/latest.md.
func (s *FSStore) SaveReport(projectName, ticketNo string, round int, traceID, markdown string) (string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	absDir, _, err := s.ResolveTicketDir(projectName, ticketNo)
	if err != nil {
		return "", err
	}
	reportsDir := filepath.Join(absDir, "reports")
	if err := os.MkdirAll(reportsDir, 0o755); err != nil {
		return "", err
	}
	slug := SafeSlug(traceID)
	if slug == "" {
		slug = "trace"
	}
	fileName := fmt.Sprintf("round_%02d_%s.md", round, slug)
	fullPath := filepath.Join(reportsDir, fileName)
	safeContent := RedactInlineCredentials(markdown)
	if err := os.WriteFile(fullPath, []byte(safeContent), 0o644); err != nil {
		return "", err
	}
	_ = os.WriteFile(filepath.Join(reportsDir, "latest.md"), []byte(safeContent), 0o644)
	return filepath.ToSlash(filepath.Join(SafeSlug(projectName), SafeSlug(ticketNo), "reports", fileName)), nil
}

// ReadLatestReport loads reports/latest.md if present.
func (s *FSStore) ReadLatestReport(projectName, ticketNo string) (string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	absDir, _, err := s.ResolveTicketDir(projectName, ticketNo)
	if err != nil {
		return "", err
	}
	raw, err := os.ReadFile(filepath.Join(absDir, "reports", "latest.md"))
	if err != nil {
		return "", err
	}
	return string(raw), nil
}

// AppendReview appends a review line to <project>/<ticket>/review.md.
func (s *FSStore) AppendReview(projectName, ticketNo, sender, note string) (string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	absDir, _, err := s.ResolveTicketDir(projectName, ticketNo)
	if err != nil {
		return "", err
	}
	reviewPath := filepath.Join(absDir, "review.md")
	existing := ""
	if raw, err := os.ReadFile(reviewPath); err == nil {
		existing = strings.TrimSpace(string(raw))
	}
	if strings.TrimSpace(sender) == "" {
		sender = "群成员"
	}
	stamped := fmt.Sprintf("- [%s] (%s) %s", time.Now().Format("2006-01-02 15:04"), sender, RedactInlineCredentials(strings.TrimSpace(note)))
	var next string
	if existing != "" {
		next = existing + "\n" + stamped + "\n"
	} else {
		next = fmt.Sprintf("# 故障复盘记录（%s / %s）\n\n%s\n", projectName, ticketNo, stamped)
	}
	if err := os.WriteFile(reviewPath, []byte(next), 0o644); err != nil {
		return "", err
	}
	return next, nil
}

// ReadReview reads review.md if present.
func (s *FSStore) ReadReview(projectName, ticketNo string) (string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	absDir, _, err := s.ResolveTicketDir(projectName, ticketNo)
	if err != nil {
		return "", err
	}
	raw, err := os.ReadFile(filepath.Join(absDir, "review.md"))
	if err != nil {
		return "", err
	}
	return string(raw), nil
}

// AppendKBConflict appends a knowledge-base conflict record into <project>/<ticket>/kb_conflicts.jsonl.
func (s *FSStore) AppendKBConflict(projectName, ticketNo string, rec KBConflictRecord) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	absDir, _, err := s.ResolveTicketDir(projectName, ticketNo)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(absDir, 0o755); err != nil {
		return err
	}
	if rec.Timestamp == "" {
		rec.Timestamp = time.Now().UTC().Format(time.RFC3339)
	}
	return appendJSONLine(filepath.Join(absDir, "kb_conflicts.jsonl"), rec)
}

func writeJSONAtomic(path string, v any) error {
	raw, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return err
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, append(raw, '\n'), 0o644); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}

func appendJSONLine(path string, v any) error {
	line, err := json.Marshal(v)
	if err != nil {
		return err
	}
	f, err := os.OpenFile(path, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o644)
	if err != nil {
		return err
	}
	_, writeErr := f.Write(append(line, '\n'))
	closeErr := f.Close()
	if writeErr != nil {
		return writeErr
	}
	return closeErr
}

func readAuditRecords(path string) []AuditRecord {
	f, err := os.Open(path)
	if err != nil {
		return nil
	}
	defer f.Close()
	var out []AuditRecord
	scanner := bufio.NewScanner(f)
	scanner.Buffer(make([]byte, 0, 64*1024), 2*1024*1024)
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if line == "" {
			continue
		}
		var rec AuditRecord
		if json.Unmarshal([]byte(line), &rec) == nil {
			out = append(out, rec)
		}
	}
	return out
}
