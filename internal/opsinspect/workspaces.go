package opsinspect

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/google/uuid"

	"github.com/Tencent/WeKnora/internal/types"
	"github.com/Tencent/WeKnora/internal/types/interfaces"
)

// WebWorkspaceSessionPrefix marks a WeKnora Session.Description as bound to an
// ops project/ticket workspace so Web follow-up turns inherit its ONES/NPC context
// and persist back into <OPS_WORKSPACE_ROOT>/<project>/<ticket>/.
const WebWorkspaceSessionPrefix = "ops-workspace:"

// FormatSessionWorkspaceMarker encodes (projectSlug, ticketSlug) into Session.Description.
func FormatSessionWorkspaceMarker(projectSlug, ticketSlug string) string {
	return WebWorkspaceSessionPrefix + projectSlug + "/" + ticketSlug
}

// ParseSessionWorkspaceMarker extracts (projectSlug, ticketSlug) from Session.Description.
func ParseSessionWorkspaceMarker(description string) (projectSlug, ticketSlug string, ok bool) {
	if !strings.HasPrefix(description, WebWorkspaceSessionPrefix) {
		return "", "", false
	}
	rest := strings.TrimSpace(strings.TrimPrefix(description, WebWorkspaceSessionPrefix))
	parts := strings.Split(rest, "/")
	if len(parts) != 2 || SafeSlug(parts[0]) != parts[0] || SafeSlug(parts[1]) != parts[1] {
		return "", "", false
	}
	return parts[0], parts[1], true
}

// TicketWorkspaceSummary is one child ticket node under a project folder.
type TicketWorkspaceSummary struct {
	ProjectSlug      string              `json:"project_slug"`
	ProjectName      string              `json:"project_name"`
	TicketSlug       string              `json:"ticket_slug"`
	TicketNo         string              `json:"ticket_no"`
	GroupName        string              `json:"group_name,omitempty"`
	Title            string              `json:"title,omitempty"`
	Status           string              `json:"status,omitempty"`
	Endpoint         string              `json:"endpoint,omitempty"`
	DeployMode       string              `json:"deploy_mode,omitempty"`
	Problem          string              `json:"problem,omitempty"`
	RoundCount       int                 `json:"round_count"`
	MessageCount     int                 `json:"message_count"`
	ReportCount      int                 `json:"report_count"`
	ConflictCount    int                 `json:"conflict_count"`
	HasReview        bool                `json:"has_review"`
	WorkspaceRelPath string              `json:"workspace_rel_path"`
	SessionLinks     []TicketSessionLink `json:"session_links,omitempty"`
	UpdatedAt        string              `json:"updated_at"`
}

// ProjectWorkspaceNode represents a parent project folder containing ticket workspaces.
type ProjectWorkspaceNode struct {
	ProjectSlug string                   `json:"project_slug"`
	ProjectName string                   `json:"project_name"`
	TicketCount int                      `json:"ticket_count"`
	UpdatedAt   string                   `json:"updated_at"`
	Tickets     []TicketWorkspaceSummary `json:"tickets"`
}

// ReportFileInfo describes one saved Markdown report inside reports/.
type ReportFileInfo struct {
	Name      string `json:"name"`
	Size      int64  `json:"size"`
	UpdatedAt string `json:"updated_at"`
}

// TicketWorkspaceDetail holds the full persisted view of one <project>/<ticket>/ directory.
type TicketWorkspaceDetail struct {
	ProjectSlug  string               `json:"project_slug"`
	TicketSlug   string               `json:"ticket_slug"`
	Snapshot     IncidentFileSnapshot `json:"snapshot"`
	Messages     []MessageRecord      `json:"messages"`
	Reports      []ReportFileInfo     `json:"reports"`
	LatestReport string               `json:"latest_report"`
	Audits       []AuditRecord        `json:"audits"`
	Conflicts    []KBConflictRecord   `json:"conflicts"`
	Review       string               `json:"review"`
}

// ContinueSessionResult is returned when opening/creating a Web chat session from a ticket workspace.
type ContinueSessionResult struct {
	SessionID   string `json:"session_id"`
	Reused      bool   `json:"reused"`
	AgentID     string `json:"agent_id,omitempty"`
	AgentMode   string `json:"agent_mode,omitempty"`
	SeededCount int    `json:"seeded_count"`
}

// WebTurnRequest carries metadata for a Web chat turn running inside an ops-workspace-bound
// or ops-agent-enabled Web session.
type WebTurnRequest struct {
	TenantID        uint64
	SessionID       string
	SessionDesc     string
	UserID          string
	AgentID         string
	AgentOpsMode    string
	AgentOpsPolicy  *types.OpsPolicy
	IsAgentMode     bool
	KnowledgeBaseID string
	Query           string
	HistoryMessages []string // Optional recent user messages (oldest first) for backfilling SSH/NPC context
}

func (s *FSStore) resolveSlugDir(projectSlug, ticketSlug string) (string, error) {
	if s == nil || s.root == "" {
		return "", errors.New("ops workspace store not configured")
	}
	ps := strings.TrimSpace(projectSlug)
	ts := strings.TrimSpace(ticketSlug)
	if ps == "" || ts == "" || SafeSlug(ps) != ps || SafeSlug(ts) != ts {
		return "", errors.New("invalid project or ticket workspace path")
	}
	absRoot, err := filepath.Abs(s.root)
	if err != nil {
		return "", err
	}
	absDir, err := filepath.Abs(filepath.Join(s.root, ps, ts))
	if err != nil {
		return "", err
	}
	if !strings.HasPrefix(absDir, absRoot+string(filepath.Separator)) {
		return "", errors.New("workspace path escapes root")
	}
	return absDir, nil
}

// LinkSessionToTicket records a WeCom or Web session reference inside incident.json.
func (s *FSStore) LinkSessionToTicket(projectName, ticketNo string, link TicketSessionLink) error {
	if s == nil || strings.TrimSpace(link.SessionID) == "" {
		return nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	absDir, _, err := s.ResolveTicketDir(projectName, ticketNo)
	if err != nil {
		return err
	}
	return s.upsertSessionLinkLocked(absDir, link)
}

func (s *FSStore) linkSessionBySlug(projectSlug, ticketSlug string, link TicketSessionLink) error {
	if s == nil || strings.TrimSpace(link.SessionID) == "" {
		return nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	absDir, err := s.resolveSlugDir(projectSlug, ticketSlug)
	if err != nil {
		return err
	}
	return s.upsertSessionLinkLocked(absDir, link)
}

func (s *FSStore) upsertSessionLinkLocked(absDir string, link TicketSessionLink) error {
	incPath := filepath.Join(absDir, "incident.json")
	raw, err := os.ReadFile(incPath)
	if err != nil {
		return err
	}
	var snap IncidentFileSnapshot
	if err := json.Unmarshal(raw, &snap); err != nil {
		return err
	}
	if link.UpdatedAt == "" {
		link.UpdatedAt = time.Now().UTC().Format(time.RFC3339)
	}
	replaced := false
	for i := range snap.SessionLinks {
		if snap.SessionLinks[i].SessionID == link.SessionID {
			snap.SessionLinks[i] = link
			replaced = true
			break
		}
	}
	if !replaced {
		snap.SessionLinks = append(snap.SessionLinks, link)
	}
	snap.UpdatedAt = time.Now().UTC().Format(time.RFC3339)
	return writeJSONAtomic(incPath, snap)
}

// ListProjectWorkspaces scans <root>/<project>/<ticket>/ for tenantID and optional search keyword.
func (s *FSStore) ListProjectWorkspaces(tenantID uint64, query string) ([]ProjectWorkspaceNode, error) {
	if s == nil || s.root == "" {
		return []ProjectWorkspaceNode{}, nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()

	projEntries, err := os.ReadDir(s.root)
	if err != nil {
		if os.IsNotExist(err) {
			return []ProjectWorkspaceNode{}, nil
		}
		return nil, err
	}

	q := strings.ToLower(strings.TrimSpace(query))
	var projects []ProjectWorkspaceNode

	for _, pe := range projEntries {
		if !pe.IsDir() {
			continue
		}
		projSlug := pe.Name()
		projDir := filepath.Join(s.root, projSlug)
		projName := projSlug
		if raw, err := os.ReadFile(filepath.Join(projDir, "project.json")); err == nil {
			var pm ProjectFileMeta
			if json.Unmarshal(raw, &pm) == nil && strings.TrimSpace(pm.ProjectName) != "" {
				projName = pm.ProjectName
			}
		}

		ticketEntries, err := os.ReadDir(projDir)
		if err != nil {
			continue
		}
		var tickets []TicketWorkspaceSummary
		latestProjUpdate := ""

		for _, te := range ticketEntries {
			if !te.IsDir() {
				continue
			}
			ticketSlug := te.Name()
			tDir := filepath.Join(projDir, ticketSlug)
			incBytes, err := os.ReadFile(filepath.Join(tDir, "incident.json"))
			if err != nil {
				continue
			}
			var snap IncidentFileSnapshot
			if err := json.Unmarshal(incBytes, &snap); err != nil {
				continue
			}
			if tenantID != 0 && snap.TenantID != 0 && snap.TenantID != tenantID {
				continue
			}
			if snap.ProjectName == "" {
				snap.ProjectName = projName
			}
			if snap.TicketNo == "" {
				snap.TicketNo = ticketSlug
			}
			groupName := strings.TrimSpace(snap.GroupName)
			if groupName == "" {
				groupName = strings.TrimSpace(snap.ONES.GroupName)
			}
			if q != "" {
				hay := strings.ToLower(strings.Join([]string{
					snap.ProjectName, snap.TicketNo, groupName, snap.ONES.Title, snap.Problem, snap.Endpoint, projSlug, ticketSlug,
				}, " "))
				if !strings.Contains(hay, q) {
					continue
				}
			}

			msgCount := countJSONLines(filepath.Join(tDir, "messages.jsonl"))
			conflictCount := countJSONLines(filepath.Join(tDir, "kb_conflicts.jsonl"))
			reportCount := countMarkdownReports(filepath.Join(tDir, "reports"))
			_, reviewErr := os.Stat(filepath.Join(tDir, "review.md"))

			updatedAt := snap.UpdatedAt
			if updatedAt == "" {
				if fi, err := os.Stat(filepath.Join(tDir, "incident.json")); err == nil {
					updatedAt = fi.ModTime().UTC().Format(time.RFC3339)
				}
			}
			if updatedAt > latestProjUpdate {
				latestProjUpdate = updatedAt
			}

			tickets = append(tickets, TicketWorkspaceSummary{
				ProjectSlug:      projSlug,
				ProjectName:      snap.ProjectName,
				TicketSlug:       ticketSlug,
				TicketNo:         snap.TicketNo,
				GroupName:        groupName,
				Title:            snap.ONES.Title,
				Status:           snap.ONES.Status,
				Endpoint:         snap.Endpoint,
				DeployMode:       snap.DeployMode,
				Problem:          snap.Problem,
				RoundCount:       snap.RoundCount,
				MessageCount:     msgCount,
				ReportCount:      reportCount,
				ConflictCount:    conflictCount,
				HasReview:        reviewErr == nil,
				WorkspaceRelPath: filepath.ToSlash(filepath.Join(projSlug, ticketSlug)),
				SessionLinks:     snap.SessionLinks,
				UpdatedAt:        updatedAt,
			})
		}

		if len(tickets) == 0 {
			continue
		}
		sort.Slice(tickets, func(i, j int) bool {
			return tickets[i].UpdatedAt > tickets[j].UpdatedAt
		})
		projects = append(projects, ProjectWorkspaceNode{
			ProjectSlug: projSlug,
			ProjectName: projName,
			TicketCount: len(tickets),
			UpdatedAt:   latestProjUpdate,
			Tickets:     tickets,
		})
	}

	sort.Slice(projects, func(i, j int) bool {
		return projects[i].UpdatedAt > projects[j].UpdatedAt
	})
	return projects, nil
}

// LoadTicketDetail reads all persisted files for <root>/<projectSlug>/<ticketSlug>/.
func (s *FSStore) LoadTicketDetail(tenantID uint64, projectSlug, ticketSlug string) (*TicketWorkspaceDetail, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	absDir, err := s.resolveSlugDir(projectSlug, ticketSlug)
	if err != nil {
		return nil, err
	}
	incBytes, err := os.ReadFile(filepath.Join(absDir, "incident.json"))
	if err != nil {
		return nil, fmt.Errorf("ticket workspace not found: %w", err)
	}
	var snap IncidentFileSnapshot
	if err := json.Unmarshal(incBytes, &snap); err != nil {
		return nil, fmt.Errorf("parse incident.json: %w", err)
	}
	if tenantID != 0 && snap.TenantID != 0 && snap.TenantID != tenantID {
		return nil, os.ErrNotExist
	}

	messages := readMessageRecords(filepath.Join(absDir, "messages.jsonl"))
	conflicts := readConflictRecords(filepath.Join(absDir, "kb_conflicts.jsonl"))
	audits := readAllAuditRecords(filepath.Join(absDir, "audits"))
	reports := listReportFiles(filepath.Join(absDir, "reports"))

	latestReport := ""
	if raw, err := os.ReadFile(filepath.Join(absDir, "reports", "latest.md")); err == nil {
		latestReport = string(raw)
	}
	review := ""
	if raw, err := os.ReadFile(filepath.Join(absDir, "review.md")); err == nil {
		review = string(raw)
	}

	return &TicketWorkspaceDetail{
		ProjectSlug:  projectSlug,
		TicketSlug:   ticketSlug,
		Snapshot:     snap,
		Messages:     messages,
		Reports:      reports,
		LatestReport: latestReport,
		Audits:       audits,
		Conflicts:    conflicts,
		Review:       review,
	}, nil
}

// ReadTicketReport safely reads one Markdown file inside <projectSlug>/<ticketSlug>/reports/.
func (s *FSStore) ReadTicketReport(tenantID uint64, projectSlug, ticketSlug, fileName string) (string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	absDir, err := s.resolveSlugDir(projectSlug, ticketSlug)
	if err != nil {
		return "", err
	}
	incBytes, err := os.ReadFile(filepath.Join(absDir, "incident.json"))
	if err != nil {
		return "", err
	}
	var snap IncidentFileSnapshot
	if err := json.Unmarshal(incBytes, &snap); err != nil {
		return "", err
	}
	if tenantID != 0 && snap.TenantID != 0 && snap.TenantID != tenantID {
		return "", os.ErrNotExist
	}

	clean := filepath.Base(strings.TrimSpace(fileName))
	if clean == "" || clean == "." || clean == ".." || clean != strings.TrimSpace(fileName) || !strings.HasSuffix(strings.ToLower(clean), ".md") {
		return "", errors.New("invalid report file name")
	}
	raw, err := os.ReadFile(filepath.Join(absDir, "reports", clean))
	if err != nil {
		return "", err
	}
	return string(raw), nil
}

// ListWorkspaces returns the persisted <Project>/<Ticket>/ tree visible to tenantID.
func (s *Service) ListWorkspaces(_ context.Context, tenantID uint64, query string) ([]ProjectWorkspaceNode, error) {
	if s == nil || s.fs == nil {
		return []ProjectWorkspaceNode{}, nil
	}
	return s.fs.ListProjectWorkspaces(tenantID, query)
}

// GetWorkspaceDetail loads one persisted ticket directory for the Web explorer.
func (s *Service) GetWorkspaceDetail(_ context.Context, tenantID uint64, projectSlug, ticketSlug string) (*TicketWorkspaceDetail, error) {
	if s == nil || s.fs == nil {
		return nil, errors.New("ops inspect service not initialized")
	}
	return s.fs.LoadTicketDetail(tenantID, projectSlug, ticketSlug)
}

// GetWorkspaceReport reads a single saved Markdown report from a ticket workspace.
func (s *Service) GetWorkspaceReport(_ context.Context, tenantID uint64, projectSlug, ticketSlug, fileName string) (string, error) {
	if s == nil || s.fs == nil {
		return "", errors.New("ops inspect service not initialized")
	}
	return s.fs.ReadTicketReport(tenantID, projectSlug, ticketSlug, fileName)
}

// AppendWorkspaceReview appends a review note from Web UI into <project>/<ticket>/review.md.
func (s *Service) AppendWorkspaceReview(_ context.Context, tenantID uint64, projectSlug, ticketSlug, sender, note string) (string, error) {
	if s == nil || s.fs == nil {
		return "", errors.New("ops inspect service not initialized")
	}
	note = strings.TrimSpace(note)
	if note == "" {
		return "", errors.New("复盘内容不能为空")
	}
	detail, err := s.fs.LoadTicketDetail(tenantID, projectSlug, ticketSlug)
	if err != nil {
		return "", err
	}
	return s.fs.AppendReview(detail.ProjectSlug, detail.TicketSlug, nonEmpty(sender, "Web成员"), note)
}

// ContinueInWebSession opens (or creates and seeds with WeCom/local history) a Web-owned
// WeKnora chat session bound to <projectSlug>/<ticketSlug> so the user can continue the
// conversation seamlessly inside WeKnora's Web chat page.
func (s *Service) ContinueInWebSession(
	ctx context.Context,
	tenantID uint64,
	ownerID string,
	projectSlug, ticketSlug, requestedAgentID string,
	sessionSvc interfaces.SessionService,
	msgSvc interfaces.MessageService,
	agentSvc interfaces.CustomAgentService,
) (*ContinueSessionResult, error) {
	if s == nil || s.fs == nil {
		return nil, errors.New("ops inspect service not initialized")
	}
	if sessionSvc == nil || msgSvc == nil {
		return nil, errors.New("session/message services are unavailable")
	}
	detail, err := s.fs.LoadTicketDetail(tenantID, projectSlug, ticketSlug)
	if err != nil {
		return nil, err
	}
	snap := detail.Snapshot

	// Resolve target agent (explicit choice -> linked agent -> tenant's matching ops agent).
	var chosenAgent *types.CustomAgent
	if agentSvc != nil {
		if strings.TrimSpace(requestedAgentID) != "" {
			if ag, err := agentSvc.GetAgentByID(ctx, strings.TrimSpace(requestedAgentID)); err == nil && ag != nil {
				chosenAgent = ag
			}
		}
		if chosenAgent == nil {
			// Try reusing the most recent linked agent ID first.
			for i := len(snap.SessionLinks) - 1; i >= 0; i-- {
				if aid := strings.TrimSpace(snap.SessionLinks[i].AgentID); aid != "" {
					if ag, err := agentSvc.GetAgentByID(ctx, aid); err == nil && ag != nil {
						chosenAgent = ag
						break
					}
				}
			}
		}
		if chosenAgent == nil {
			if agents, err := agentSvc.ListAgents(ctx); err == nil {
				wantMode := OpsModeQAOnly
				if strings.TrimSpace(snap.Endpoint) != "" {
					wantMode = OpsModeRemoteDebug
				}
				for _, ag := range agents {
					if ag == nil {
						continue
					}
					pol := ResolvePolicy(ag.Config.OpsMode, ag.Config.OpsPolicy)
					if !pol.Enabled {
						continue
					}
					if (wantMode == OpsModeRemoteDebug && pol.EnableReadonlySSH) ||
						(wantMode == OpsModeQAOnly && !pol.EnableReadonlySSH) {
						chosenAgent = ag
						break
					}
				}
				if chosenAgent == nil {
					for _, ag := range agents {
						if ag != nil && ResolvePolicy(ag.Config.OpsMode, ag.Config.OpsPolicy).Enabled {
							chosenAgent = ag
							break
						}
					}
				}
			}
		}
	}

	var chosenAgentID, chosenAgentMode, chosenBotRole string
	var lastState *types.SessionLastRequestState
	if chosenAgent != nil {
		chosenAgentID = chosenAgent.ID
		chosenAgentMode = chosenAgent.Config.AgentMode
		chosenBotRole = NormalizeOpsMode(chosenAgent.Config.OpsMode)
		lastState = &types.SessionLastRequestState{
			AgentID:          chosenAgent.ID,
			AgentEnabled:     chosenAgent.IsAgentMode(),
			ModelID:          chosenAgent.Config.ModelID,
			KnowledgeBaseIDs: chosenAgent.Config.KnowledgeBases,
		}
	}

	// Reuse existing Web session for this (ownerID, projectSlug, ticketSlug) if still alive.
	for i := len(snap.SessionLinks) - 1; i >= 0; i-- {
		link := snap.SessionLinks[i]
		if link.Source == "web" && link.UserID == ownerID && link.SessionID != "" {
			if existing, err := sessionSvc.GetSession(ctx, link.SessionID); err == nil && existing != nil {
				if lastState != nil && strings.TrimSpace(requestedAgentID) != "" {
					_ = sessionSvc.UpdateSessionLastRequestState(ctx, existing.ID, lastState)
				}
				return &ContinueSessionResult{
					SessionID: existing.ID,
					Reused:    true,
					AgentID:   chosenAgentID,
					AgentMode: chosenAgentMode,
				}, nil
			}
		}
	}

	// Create a new Web-owned session tagged with ops-workspace:<projectSlug>/<ticketSlug>.
	// Prefer the group session name (or ticket title) so each WeCom group appears as a clean standalone session.
	title := strings.TrimSpace(snap.GroupName)
	if title == "" {
		title = strings.TrimSpace(snap.ONES.GroupName)
	}
	if title == "" {
		title = strings.TrimSpace(snap.ONES.Title)
	}
	if title == "" {
		title = fmt.Sprintf("[%s / %s]", snap.ProjectName, snap.TicketNo)
	} else if snap.ProjectName != "" && !strings.Contains(strings.ToUpper(title), strings.ToUpper(snap.ProjectName)) {
		title = fmt.Sprintf("[%s] %s", snap.ProjectName, title)
	}
	newSess := &types.Session{
		TenantID:         tenantID,
		UserID:           ownerID,
		Title:            truncateRunes(title, 100),
		Description:      FormatSessionWorkspaceMarker(projectSlug, ticketSlug),
		LastRequestState: lastState,
	}
	created, err := sessionSvc.CreateSession(ctx, newSess)
	if err != nil {
		return nil, fmt.Errorf("create web continuation session: %w", err)
	}
	if lastState != nil {
		_ = sessionSvc.UpdateSessionLastRequestState(ctx, created.ID, lastState)
	}

	// Seed historical messages from <project>/<ticket>/messages.jsonl so Web chat displays full context.
	seeded := seedWebSessionMessages(ctx, msgSvc, created.ID, detail.Messages)

	_ = s.fs.linkSessionBySlug(projectSlug, ticketSlug, TicketSessionLink{
		SessionID: created.ID,
		UserID:    ownerID,
		AgentID:   chosenAgentID,
		BotRole:   chosenBotRole,
		Source:    "web",
		UpdatedAt: time.Now().UTC().Format(time.RFC3339),
	})

	return &ContinueSessionResult{
		SessionID:   created.ID,
		Reused:      false,
		AgentID:     chosenAgentID,
		AgentMode:   chosenAgentMode,
		SeededCount: seeded,
	}, nil
}

func seedWebSessionMessages(ctx context.Context, msgSvc interfaces.MessageService, sessionID string, records []MessageRecord) int {
	if len(records) == 0 {
		return 0
	}
	// Cap seeded history to the most recent 60 messages to keep session load fast.
	start := 0
	if len(records) > 60 {
		start = len(records) - 60
	}
	seeded := 0
	currentReqID := uuid.NewString()
	for _, rec := range records[start:] {
		if rec.Role != "user" && rec.Role != "assistant" {
			continue
		}
		content := strings.TrimSpace(rec.Content)
		if content == "" {
			continue
		}
		if rec.Role == "user" {
			currentReqID = uuid.NewString()
			if rec.Sender != "" && !strings.HasPrefix(rec.Sender, "Web:") {
				content = fmt.Sprintf("[%s] %s", rec.Sender, content)
			}
		}
		ts := time.Now()
		if parsed, err := time.Parse(time.RFC3339, rec.Timestamp); err == nil {
			ts = parsed
		}
		msg := &types.Message{
			RequestID:   currentReqID,
			SessionID:   sessionID,
			Role:        rec.Role,
			Content:     content,
			IsCompleted: true,
			CreatedAt:   ts,
			UpdatedAt:   ts,
		}
		if _, err := msgSvc.CreateMessage(ctx, msg); err == nil {
			seeded++
		}
	}
	return seeded
}

// PrepareWebTurn binds an ops-workspace Web chat turn (or standalone ops-agent Web chat turn)
// to its persisted ONES/NPC/SSH context, parses any inline/historical SSH credentials from the
// conversation, and appends the redacted Web user message to messages.jsonl when applicable.
// Returns (nil, nil) if the session is neither an ops-workspace session nor using an ops-enabled agent.
func (s *Service) PrepareWebTurn(ctx context.Context, req WebTurnRequest) (*TurnContext, error) {
	if s == nil {
		return nil, nil
	}
	projSlug, ticketSlug, isWorkspace := ParseSessionWorkspaceMarker(req.SessionDesc)
	agentPolicy := ResolvePolicy(req.AgentOpsMode, req.AgentOpsPolicy)
	if !isWorkspace && !agentPolicy.Enabled {
		return nil, nil
	}
	if isWorkspace && s.fs == nil {
		return nil, nil
	}

	webChatKey := ""
	if sid := strings.TrimSpace(req.SessionID); sid != "" {
		webChatKey = "web:" + sid
	}

	var inc *OpsIncidentContext
	var activeGroupBinding *OpsIncidentContext

	if isWorkspace {
		detail, err := s.fs.LoadTicketDetail(req.TenantID, projSlug, ticketSlug)
		if err != nil {
			return nil, err
		}
		snap := detail.Snapshot

		inc = &OpsIncidentContext{
			TenantID:         req.TenantID,
			ChatID:           snap.ChatID,
			ChatType:         "group",
			ProjectName:      snap.ProjectName,
			TicketNo:         snap.TicketNo,
			ONES:             snap.ONES,
			Endpoint:         snap.Endpoint,
			AccessViaNPC:     snap.AccessViaNPC,
			DeployMode:       nonEmpty(snap.DeployMode, "single"),
			Modules:          snap.Modules,
			DeviceOrPoint:    snap.DeviceOrPoint,
			Problem:          snap.Problem,
			Requirement:      snap.Requirement,
			ExtraNotes:       snap.ExtraNotes,
			LastCommands:     snap.LastCommands,
			RoundCount:       snap.RoundCount,
			WorkspaceRelPath: snap.WorkspaceRelPath,
			Status:           "active",
		}
		// If this group is still actively bound to the same ticket in DB, inherit any inline encrypted SSH override.
		if snap.ChatID != "" {
			if active, err := s.GetContext(ctx, req.TenantID, snap.ChatID); err == nil && active != nil &&
				strings.EqualFold(active.TicketNo, snap.TicketNo) {
				activeGroupBinding = active
				if strings.TrimSpace(active.SSHUser) != "" {
					inc.SSHUser = active.SSHUser
				}
				if strings.TrimSpace(active.SSHPasswordEnc) != "" {
					inc.SSHPasswordEnc = active.SSHPasswordEnc
				}
			}
		}
		// Inherit any Web-session-scoped overrides (e.g. credentials/endpoint pasted in an earlier Web turn).
		if webChatKey != "" {
			if webSaved, err := s.GetContext(ctx, req.TenantID, webChatKey); err == nil && webSaved != nil {
				if strings.TrimSpace(webSaved.Endpoint) != "" {
					inc.Endpoint = preferEndpointWithPort(webSaved.Endpoint, inc.Endpoint)
				}
				if strings.TrimSpace(webSaved.SSHUser) != "" {
					inc.SSHUser = webSaved.SSHUser
				}
				if strings.TrimSpace(webSaved.SSHPasswordEnc) != "" {
					inc.SSHPasswordEnc = webSaved.SSHPasswordEnc
				}
			}
		}
	} else {
		if webChatKey != "" {
			if existing, err := s.GetContext(ctx, req.TenantID, webChatKey); err == nil && existing != nil {
				inc = existing
			}
		}
		if inc == nil {
			inc = &OpsIncidentContext{
				ID:         uuid.NewString(),
				TenantID:   req.TenantID,
				ChatID:     webChatKey,
				ChatType:   "web",
				DeployMode: "single",
				Status:     "active",
			}
		}
	}

	// Recover SSH/NPC context from prior unredacted messages in the session if missing,
	// then overlay any NPC/SSH/ONES fields provided in the current Web query.
	histChanged, histNonSecret := backfillIncidentFromHistory(inc, req.HistoryMessages)
	parsed := ParseMessage(req.Query)
	curChanged, curNonSecret := mergeParsedIntoIncident(inc, parsed)

	mode := NormalizeOpsMode(req.AgentOpsMode)
	if mode == OpsModeNone {
		if req.IsAgentMode && strings.TrimSpace(inc.Endpoint) != "" {
			mode = OpsModeRemoteDebug
		} else {
			mode = OpsModeQAOnly
		}
	}
	policy := ResolvePolicy(mode, req.AgentOpsPolicy)
	effectiveRole := policy.EffectiveBotRole()

	if (histChanged || curChanged) && s.db != nil {
		if !isWorkspace {
			if inc.ChatID != "" && (inc.ONES.HasContext() || inc.Endpoint != "" || inc.Problem != "" || inc.SSHUser != "" || inc.SSHPasswordEnc != "") {
				if policy.PersistWorkspace && s.fs != nil && inc.HasDirectoryKeys() {
					if _, relPath, dirErr := s.fs.EnsureTicketDir(inc); dirErr == nil {
						inc.WorkspaceRelPath = relPath
					}
				}
				_ = s.upsertContext(ctx, inc)
			}
		} else {
			if webChatKey != "" {
				webCopy := *inc
				webCopy.ID = ""
				webCopy.ChatID = webChatKey
				webCopy.ChatType = "web"
				_ = s.upsertContext(ctx, &webCopy)
			}
			if activeGroupBinding != nil {
				activeGroupBinding.Endpoint = inc.Endpoint
				activeGroupBinding.AccessViaNPC = inc.AccessViaNPC
				activeGroupBinding.SSHUser = inc.SSHUser
				activeGroupBinding.SSHPasswordEnc = inc.SSHPasswordEnc
				activeGroupBinding.DeployMode = inc.DeployMode
				_ = s.upsertContext(ctx, activeGroupBinding)
			}
			if (histNonSecret || curNonSecret) && policy.PersistWorkspace && s.fs != nil && inc.HasDirectoryKeys() {
				_, _, _ = s.fs.EnsureTicketDir(inc)
			}
		}
	}

	redacted := strings.TrimSpace(RedactInlineCredentials(req.Query))
	if policy.PersistWorkspace && s.fs != nil && redacted != "" && inc.HasDirectoryKeys() {
		pKey, sKey := inc.WorkspaceDirKeys()
		_ = s.fs.AppendMessage(pKey, sKey, MessageRecord{
			Role:    "user",
			BotRole: effectiveRole,
			Sender:  "Web:" + nonEmpty(req.UserID, "user"),
			Kind:    "chat",
			Content: redacted,
		})
	}

	traceID := fmt.Sprintf("web_%s_%s", time.Now().Format("20060102_150405"), uuid.NewString()[:8])
	policyCopy := policy
	return &TurnContext{
		TenantID:        req.TenantID,
		ChatID:          inc.ChatID,
		SessionID:       req.SessionID,
		UserID:          req.UserID,
		AgentID:         req.AgentID,
		OpsMode:         effectiveRole,
		Policy:          &policyCopy,
		TraceID:         traceID,
		KnowledgeBaseID: req.KnowledgeBaseID,
		Context:         inc,
	}, nil
}

func countJSONLines(path string) int {
	f, err := os.Open(path)
	if err != nil {
		return 0
	}
	defer f.Close()
	n := 0
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 0, 32*1024), 2*1024*1024)
	for sc.Scan() {
		if strings.TrimSpace(sc.Text()) != "" {
			n++
		}
	}
	return n
}

func countMarkdownReports(dir string) int {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return 0
	}
	n := 0
	for _, e := range entries {
		if !e.IsDir() && strings.HasSuffix(strings.ToLower(e.Name()), ".md") && e.Name() != "latest.md" {
			n++
		}
	}
	return n
}

func listReportFiles(dir string) []ReportFileInfo {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return []ReportFileInfo{}
	}
	var out []ReportFileInfo
	for _, e := range entries {
		if e.IsDir() || !strings.HasSuffix(strings.ToLower(e.Name()), ".md") {
			continue
		}
		info, err := e.Info()
		if err != nil {
			continue
		}
		out = append(out, ReportFileInfo{
			Name:      e.Name(),
			Size:      info.Size(),
			UpdatedAt: info.ModTime().UTC().Format(time.RFC3339),
		})
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Name == "latest.md" {
			return true
		}
		if out[j].Name == "latest.md" {
			return false
		}
		return out[i].Name > out[j].Name
	})
	return out
}

func readMessageRecords(path string) []MessageRecord {
	f, err := os.Open(path)
	if err != nil {
		return []MessageRecord{}
	}
	defer f.Close()
	var out []MessageRecord
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 0, 64*1024), 4*1024*1024)
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if line == "" {
			continue
		}
		var rec MessageRecord
		if json.Unmarshal([]byte(line), &rec) == nil {
			out = append(out, rec)
		}
	}
	if out == nil {
		return []MessageRecord{}
	}
	return out
}

func readConflictRecords(path string) []KBConflictRecord {
	f, err := os.Open(path)
	if err != nil {
		return []KBConflictRecord{}
	}
	defer f.Close()
	var out []KBConflictRecord
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 0, 64*1024), 2*1024*1024)
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if line == "" {
			continue
		}
		var rec KBConflictRecord
		if json.Unmarshal([]byte(line), &rec) == nil {
			out = append(out, rec)
		}
	}
	if out == nil {
		return []KBConflictRecord{}
	}
	return out
}

func readAllAuditRecords(auditsDir string) []AuditRecord {
	entries, err := os.ReadDir(auditsDir)
	if err != nil {
		return []AuditRecord{}
	}
	var all []AuditRecord
	for _, e := range entries {
		if e.IsDir() || !strings.HasSuffix(strings.ToLower(e.Name()), ".jsonl") {
			continue
		}
		all = append(all, readAuditRecords(filepath.Join(auditsDir, e.Name()))...)
	}
	sort.Slice(all, func(i, j int) bool {
		return all[i].Timestamp > all[j].Timestamp
	})
	if all == nil {
		return []AuditRecord{}
	}
	return all
}

func truncateRunes(s string, max int) string {
	r := []rune(s)
	if len(r) <= max {
		return s
	}
	return string(r[:max])
}
