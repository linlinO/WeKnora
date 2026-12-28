package service

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/google/uuid"
	"gorm.io/gorm"

	"github.com/Tencent/WeKnora/internal/models/api"
	"github.com/Tencent/WeKnora/internal/types"
	"github.com/Tencent/WeKnora/internal/types/interfaces"
)

var (
	ErrModelProfileNotFound     = errors.New("model profile not found")
	ErrRetrievalProfileNotFound = errors.New("retrieval profile not found")
)

type agentProfileService struct {
	db *gorm.DB
}

// NewAgentProfileService creates a GORM-backed AgentProfileService.
func NewAgentProfileService(db *gorm.DB) interfaces.AgentProfileService {
	return &agentProfileService{db: db}
}

func (s *agentProfileService) requireDBAndTenant(ctx context.Context) (uint64, error) {
	if s == nil || s.db == nil {
		return 0, errors.New("agent profile storage is not initialized")
	}
	tenantID, ok := types.TenantIDFromContext(ctx)
	if !ok {
		return 0, errors.New("unauthorized: missing tenant context")
	}
	return tenantID, nil
}

func validateModelProfilePayload(req *types.ModelProfilePayload) (string, error) {
	if req == nil {
		return "", errors.New("request body is required")
	}
	if strings.TrimSpace(req.Name) == "" {
		return "", errors.New("name is required")
	}
	if req.Temperature != nil && (*req.Temperature < 0 || *req.Temperature > 2) {
		return "", errors.New("temperature must be between 0 and 2")
	}
	if req.MaxCompletionTokens < 0 {
		return "", errors.New("max_completion_tokens must be >= 0")
	}
	if req.LLMCallTimeoutSec < 0 {
		return "", errors.New("llm_call_timeout_sec must be >= 0")
	}
	effort := strings.TrimSpace(req.ReasoningEffort)
	if effort != "" {
		parsed, ok := api.ParseReasoningEffort(effort)
		if !ok {
			return "", fmt.Errorf("invalid reasoning_effort %q: must be one of %v", effort, api.AllReasoningEfforts)
		}
		effort = string(parsed)
	}
	return effort, nil
}

func validateRetrievalProfilePayload(req *types.RetrievalProfilePayload) (string, error) {
	if req == nil {
		return "", errors.New("request body is required")
	}
	if strings.TrimSpace(req.Name) == "" {
		return "", errors.New("name is required")
	}
	strategy := strings.TrimSpace(req.Strategy)
	if strategy == "" {
		strategy = types.RetrievalStrategyChunkRAG
	}
	if err := types.ValidateRetrievalStrategy(strategy); err != nil {
		return "", err
	}
	if bs := strings.TrimSpace(req.BoundaryStrategy); bs != "" {
		tmp := types.CustomAgentConfig{BoundaryStrategy: bs}
		if err := tmp.ValidateBoundaryStrategy(); err != nil {
			return "", err
		}
	}
	if fs := strings.TrimSpace(req.FallbackStrategy); fs != "" && fs != "fixed" && fs != "model" {
		return "", fmt.Errorf("invalid fallback_strategy %q: must be 'fixed' or 'model'", fs)
	}
	return strategy, nil
}

func buildModelRevision(
	profileID string,
	revision int,
	req *types.ModelProfilePayload,
	effort string,
	actor string,
	now time.Time,
) *types.ModelProfileRevision {
	temp := 0.7
	if req.Temperature != nil {
		temp = *req.Temperature
	}
	rev := &types.ModelProfileRevision{
		ProfileID:           profileID,
		Revision:            revision,
		PrimaryModelID:      strings.TrimSpace(req.PrimaryModelID),
		QueryModelID:        strings.TrimSpace(req.QueryModelID),
		Temperature:         temp,
		MaxCompletionTokens: req.MaxCompletionTokens,
		ReasoningEffort:     effort,
		LLMCallTimeoutSec:   req.LLMCallTimeoutSec,
		RoutingPolicy:       req.RoutingPolicy,
		CreatedBy:           actor,
		CreatedAt:           now,
	}
	rev.EncodeFields()
	return rev
}

func buildRetrievalRevision(
	profileID string,
	revision int,
	req *types.RetrievalProfilePayload,
	strategy string,
	actor string,
	now time.Time,
) *types.RetrievalProfileRevision {
	embTopK := 10
	if req.EmbeddingTopK != nil {
		embTopK = *req.EmbeddingTopK
	}
	kwThresh := 0.3
	if req.KeywordThreshold != nil {
		kwThresh = *req.KeywordThreshold
	}
	vecThresh := 0.5
	if req.VectorThreshold != nil {
		vecThresh = *req.VectorThreshold
	}
	rrTopK := 5
	if req.RerankTopK != nil {
		rrTopK = *req.RerankTopK
	}
	rrThresh := 0.5
	if req.RerankThreshold != nil {
		rrThresh = *req.RerankThreshold
	}
	faqPrio := true
	if req.FAQPriorityEnabled != nil {
		faqPrio = *req.FAQPriorityEnabled
	}
	faqDirect := 0.9
	if req.FAQDirectAnswerThreshold != nil {
		faqDirect = *req.FAQDirectAnswerThreshold
	}
	faqBoost := 1.2
	if req.FAQScoreBoost != nil {
		faqBoost = *req.FAQScoreBoost
	}
	queryExp := true
	if req.EnableQueryExpansion != nil {
		queryExp = *req.EnableQueryExpansion
	}
	rewrite := true
	if req.EnableRewrite != nil {
		rewrite = *req.EnableRewrite
	}
	citation := true
	if req.CitationEnabled != nil {
		citation = *req.CitationEnabled
	}
	fallbackStrat := strings.TrimSpace(req.FallbackStrategy)
	if fallbackStrat == "" {
		fallbackStrat = "model"
	}

	rev := &types.RetrievalProfileRevision{
		ProfileID:                profileID,
		Revision:                 revision,
		Strategy:                 strategy,
		RerankModelID:            strings.TrimSpace(req.RerankModelID),
		AllowSearchWithoutRerank: req.AllowSearchWithoutRerank,
		EmbeddingTopK:            embTopK,
		KeywordThreshold:         kwThresh,
		VectorThreshold:          vecThresh,
		RerankTopK:               rrTopK,
		RerankThreshold:          rrThresh,
		FAQPriorityEnabled:       faqPrio,
		FAQDirectAnswerThreshold: faqDirect,
		FAQScoreBoost:            faqBoost,
		EnableQueryExpansion:     queryExp,
		EnableRewrite:            rewrite,
		BoundaryStrategy:         strings.TrimSpace(req.BoundaryStrategy),
		FallbackStrategy:         fallbackStrat,
		FallbackResponse:         req.FallbackResponse,
		CitationEnabled:          citation,
		CreatedBy:                actor,
		CreatedAt:                now,
	}
	rev.ContentSHA256 = rev.ComputeContentSHA256()
	return rev
}

// ---------- ModelProfile CRUD (append-only revisions) ----------

func (s *agentProfileService) CreateModelProfile(ctx context.Context, req *types.ModelProfilePayload) (*types.ModelProfileDetail, error) {
	tenantID, err := s.requireDBAndTenant(ctx)
	if err != nil {
		return nil, err
	}
	effort, err := validateModelProfilePayload(req)
	if err != nil {
		return nil, err
	}

	actor, _ := types.UserIDFromContext(ctx)
	now := time.Now().UTC()
	profileID := "mp-" + strings.ReplaceAll(uuid.NewString(), "-", "")[:16]

	profile := types.ModelProfile{
		ID:              profileID,
		TenantID:        tenantID,
		Name:            strings.TrimSpace(req.Name),
		Description:     strings.TrimSpace(req.Description),
		CurrentRevision: 1,
		CreatedBy:       actor,
		CreatedAt:       now,
		UpdatedAt:       now,
	}
	rev := buildModelRevision(profileID, 1, req, effort, actor, now)

	err = s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if err := tx.Create(&profile).Error; err != nil {
			return err
		}
		return tx.Create(rev).Error
	})
	if err != nil {
		return nil, err
	}
	rev.DecodeFields()
	return &types.ModelProfileDetail{
		ModelProfile: profile,
		Current:      rev,
	}, nil
}

func (s *agentProfileService) ListModelProfiles(ctx context.Context) ([]*types.ModelProfileDetail, error) {
	tenantID, err := s.requireDBAndTenant(ctx)
	if err != nil {
		return nil, err
	}
	var profiles []types.ModelProfile
	if err := s.db.WithContext(ctx).
		Where("tenant_id = ?", tenantID).
		Order("updated_at DESC").
		Find(&profiles).Error; err != nil {
		return nil, err
	}
	if len(profiles) == 0 {
		return []*types.ModelProfileDetail{}, nil
	}
	ids := make([]string, 0, len(profiles))
	for _, p := range profiles {
		ids = append(ids, p.ID)
	}
	var revisions []types.ModelProfileRevision
	if err := s.db.WithContext(ctx).
		Where("profile_id IN ?", ids).
		Find(&revisions).Error; err != nil {
		return nil, err
	}
	revByKey := make(map[string]*types.ModelProfileRevision, len(revisions))
	for i := range revisions {
		revisions[i].DecodeFields()
		k := fmt.Sprintf("%s@%d", revisions[i].ProfileID, revisions[i].Revision)
		revByKey[k] = &revisions[i]
	}

	out := make([]*types.ModelProfileDetail, 0, len(profiles))
	for _, p := range profiles {
		k := fmt.Sprintf("%s@%d", p.ID, p.CurrentRevision)
		out = append(out, &types.ModelProfileDetail{
			ModelProfile: p,
			Current:      revByKey[k],
		})
	}
	return out, nil
}

func (s *agentProfileService) GetModelProfile(ctx context.Context, id string) (*types.ModelProfileDetail, error) {
	tenantID, err := s.requireDBAndTenant(ctx)
	if err != nil {
		return nil, err
	}
	id = strings.TrimSpace(id)
	if id == "" {
		return nil, errors.New("profile id is required")
	}
	var profile types.ModelProfile
	if err := s.db.WithContext(ctx).
		Where("id = ? AND tenant_id = ?", id, tenantID).
		First(&profile).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, ErrModelProfileNotFound
		}
		return nil, err
	}
	var rev types.ModelProfileRevision
	if err := s.db.WithContext(ctx).
		Where("profile_id = ? AND revision = ?", profile.ID, profile.CurrentRevision).
		First(&rev).Error; err != nil {
		if !errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, err
		}
		return &types.ModelProfileDetail{ModelProfile: profile}, nil
	}
	rev.DecodeFields()
	return &types.ModelProfileDetail{
		ModelProfile: profile,
		Current:      &rev,
	}, nil
}

// UpdateModelProfile appends a new immutable revision (revision = current_revision + 1)
// and advances the pointer table's current_revision. Historical rows are NEVER updated.
func (s *agentProfileService) UpdateModelProfile(ctx context.Context, id string, req *types.ModelProfilePayload) (*types.ModelProfileDetail, error) {
	tenantID, err := s.requireDBAndTenant(ctx)
	if err != nil {
		return nil, err
	}
	id = strings.TrimSpace(id)
	if id == "" {
		return nil, errors.New("profile id is required")
	}
	effort, err := validateModelProfilePayload(req)
	if err != nil {
		return nil, err
	}
	actor, _ := types.UserIDFromContext(ctx)
	now := time.Now().UTC()

	var updatedProfile types.ModelProfile
	var newRev *types.ModelProfileRevision
	err = s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var existing types.ModelProfile
		if err := tx.Where("id = ? AND tenant_id = ?", id, tenantID).First(&existing).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return ErrModelProfileNotFound
			}
			return err
		}
		nextRev := existing.CurrentRevision + 1
		newRev = buildModelRevision(existing.ID, nextRev, req, effort, actor, now)
		// Strictly append-only INSERT into model_profile_revisions.
		if err := tx.Create(newRev).Error; err != nil {
			return err
		}
		existing.Name = strings.TrimSpace(req.Name)
		existing.Description = strings.TrimSpace(req.Description)
		existing.CurrentRevision = nextRev
		existing.UpdatedAt = now
		if err := tx.Model(&types.ModelProfile{}).
			Where("id = ? AND tenant_id = ?", existing.ID, tenantID).
			Updates(map[string]any{
				"name":             existing.Name,
				"description":      existing.Description,
				"current_revision": existing.CurrentRevision,
				"updated_at":       existing.UpdatedAt,
			}).Error; err != nil {
			return err
		}
		updatedProfile = existing
		return nil
	})
	if err != nil {
		return nil, err
	}
	newRev.DecodeFields()
	return &types.ModelProfileDetail{
		ModelProfile: updatedProfile,
		Current:      newRev,
	}, nil
}

func (s *agentProfileService) DeleteModelProfile(ctx context.Context, id string) error {
	tenantID, err := s.requireDBAndTenant(ctx)
	if err != nil {
		return err
	}
	id = strings.TrimSpace(id)
	if id == "" {
		return errors.New("profile id is required")
	}
	res := s.db.WithContext(ctx).
		Where("id = ? AND tenant_id = ?", id, tenantID).
		Delete(&types.ModelProfile{})
	if res.Error != nil {
		return res.Error
	}
	if res.RowsAffected == 0 {
		return ErrModelProfileNotFound
	}
	return nil
}

func (s *agentProfileService) ListModelProfileRevisions(ctx context.Context, id string) ([]*types.ModelProfileRevision, error) {
	tenantID, err := s.requireDBAndTenant(ctx)
	if err != nil {
		return nil, err
	}
	id = strings.TrimSpace(id)
	if id == "" {
		return nil, errors.New("profile id is required")
	}
	var profile types.ModelProfile
	if err := s.db.WithContext(ctx).
		Unscoped().
		Where("id = ? AND tenant_id = ?", id, tenantID).
		First(&profile).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, ErrModelProfileNotFound
		}
		return nil, err
	}
	var rows []*types.ModelProfileRevision
	if err := s.db.WithContext(ctx).
		Where("profile_id = ?", id).
		Order("revision DESC").
		Find(&rows).Error; err != nil {
		return nil, err
	}
	for _, row := range rows {
		row.DecodeFields()
	}
	return rows, nil
}

func (s *agentProfileService) GetModelProfileCurrentRevision(ctx context.Context, tenantID uint64, id string) (*types.ModelProfileRevision, error) {
	if s == nil || s.db == nil {
		return nil, errors.New("agent profile storage is not initialized")
	}
	id = strings.TrimSpace(id)
	if id == "" {
		return nil, nil
	}
	var profile types.ModelProfile
	if err := s.db.WithContext(ctx).
		Where("id = ? AND tenant_id = ?", id, tenantID).
		First(&profile).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, ErrModelProfileNotFound
		}
		return nil, err
	}
	var rev types.ModelProfileRevision
	if err := s.db.WithContext(ctx).
		Where("profile_id = ? AND revision = ?", profile.ID, profile.CurrentRevision).
		First(&rev).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, ErrModelProfileNotFound
		}
		return nil, err
	}
	rev.DecodeFields()
	return &rev, nil
}

// ---------- RetrievalProfile CRUD (append-only revisions) ----------

func (s *agentProfileService) CreateRetrievalProfile(ctx context.Context, req *types.RetrievalProfilePayload) (*types.RetrievalProfileDetail, error) {
	tenantID, err := s.requireDBAndTenant(ctx)
	if err != nil {
		return nil, err
	}
	strategy, err := validateRetrievalProfilePayload(req)
	if err != nil {
		return nil, err
	}

	actor, _ := types.UserIDFromContext(ctx)
	now := time.Now().UTC()
	profileID := "rp-" + strings.ReplaceAll(uuid.NewString(), "-", "")[:16]

	profile := types.RetrievalProfile{
		ID:              profileID,
		TenantID:        tenantID,
		Name:            strings.TrimSpace(req.Name),
		Description:     strings.TrimSpace(req.Description),
		CurrentRevision: 1,
		CreatedBy:       actor,
		CreatedAt:       now,
		UpdatedAt:       now,
	}
	rev := buildRetrievalRevision(profileID, 1, req, strategy, actor, now)

	err = s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if err := tx.Create(&profile).Error; err != nil {
			return err
		}
		return tx.Create(rev).Error
	})
	if err != nil {
		return nil, err
	}
	return &types.RetrievalProfileDetail{
		RetrievalProfile: profile,
		Current:          rev,
	}, nil
}

func (s *agentProfileService) ListRetrievalProfiles(ctx context.Context) ([]*types.RetrievalProfileDetail, error) {
	tenantID, err := s.requireDBAndTenant(ctx)
	if err != nil {
		return nil, err
	}
	var profiles []types.RetrievalProfile
	if err := s.db.WithContext(ctx).
		Where("tenant_id = ?", tenantID).
		Order("updated_at DESC").
		Find(&profiles).Error; err != nil {
		return nil, err
	}
	if len(profiles) == 0 {
		return []*types.RetrievalProfileDetail{}, nil
	}
	ids := make([]string, 0, len(profiles))
	for _, p := range profiles {
		ids = append(ids, p.ID)
	}
	var revisions []types.RetrievalProfileRevision
	if err := s.db.WithContext(ctx).
		Where("profile_id IN ?", ids).
		Find(&revisions).Error; err != nil {
		return nil, err
	}
	revByKey := make(map[string]*types.RetrievalProfileRevision, len(revisions))
	for i := range revisions {
		k := fmt.Sprintf("%s@%d", revisions[i].ProfileID, revisions[i].Revision)
		revByKey[k] = &revisions[i]
	}

	out := make([]*types.RetrievalProfileDetail, 0, len(profiles))
	for _, p := range profiles {
		k := fmt.Sprintf("%s@%d", p.ID, p.CurrentRevision)
		out = append(out, &types.RetrievalProfileDetail{
			RetrievalProfile: p,
			Current:          revByKey[k],
		})
	}
	return out, nil
}

func (s *agentProfileService) GetRetrievalProfile(ctx context.Context, id string) (*types.RetrievalProfileDetail, error) {
	tenantID, err := s.requireDBAndTenant(ctx)
	if err != nil {
		return nil, err
	}
	id = strings.TrimSpace(id)
	if id == "" {
		return nil, errors.New("profile id is required")
	}
	var profile types.RetrievalProfile
	if err := s.db.WithContext(ctx).
		Where("id = ? AND tenant_id = ?", id, tenantID).
		First(&profile).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, ErrRetrievalProfileNotFound
		}
		return nil, err
	}
	var rev types.RetrievalProfileRevision
	if err := s.db.WithContext(ctx).
		Where("profile_id = ? AND revision = ?", profile.ID, profile.CurrentRevision).
		First(&rev).Error; err != nil {
		if !errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, err
		}
		return &types.RetrievalProfileDetail{RetrievalProfile: profile}, nil
	}
	return &types.RetrievalProfileDetail{
		RetrievalProfile: profile,
		Current:          &rev,
	}, nil
}

// UpdateRetrievalProfile appends a new immutable revision (revision = current_revision + 1)
// and advances the pointer table's current_revision. Historical rows are NEVER updated.
func (s *agentProfileService) UpdateRetrievalProfile(ctx context.Context, id string, req *types.RetrievalProfilePayload) (*types.RetrievalProfileDetail, error) {
	tenantID, err := s.requireDBAndTenant(ctx)
	if err != nil {
		return nil, err
	}
	id = strings.TrimSpace(id)
	if id == "" {
		return nil, errors.New("profile id is required")
	}
	strategy, err := validateRetrievalProfilePayload(req)
	if err != nil {
		return nil, err
	}
	actor, _ := types.UserIDFromContext(ctx)
	now := time.Now().UTC()

	var updatedProfile types.RetrievalProfile
	var newRev *types.RetrievalProfileRevision
	err = s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var existing types.RetrievalProfile
		if err := tx.Where("id = ? AND tenant_id = ?", id, tenantID).First(&existing).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return ErrRetrievalProfileNotFound
			}
			return err
		}
		nextRev := existing.CurrentRevision + 1
		newRev = buildRetrievalRevision(existing.ID, nextRev, req, strategy, actor, now)
		// Strictly append-only INSERT into retrieval_profile_revisions.
		if err := tx.Create(newRev).Error; err != nil {
			return err
		}
		existing.Name = strings.TrimSpace(req.Name)
		existing.Description = strings.TrimSpace(req.Description)
		existing.CurrentRevision = nextRev
		existing.UpdatedAt = now
		if err := tx.Model(&types.RetrievalProfile{}).
			Where("id = ? AND tenant_id = ?", existing.ID, tenantID).
			Updates(map[string]any{
				"name":             existing.Name,
				"description":      existing.Description,
				"current_revision": existing.CurrentRevision,
				"updated_at":       existing.UpdatedAt,
			}).Error; err != nil {
			return err
		}
		updatedProfile = existing
		return nil
	})
	if err != nil {
		return nil, err
	}
	return &types.RetrievalProfileDetail{
		RetrievalProfile: updatedProfile,
		Current:          newRev,
	}, nil
}

func (s *agentProfileService) DeleteRetrievalProfile(ctx context.Context, id string) error {
	tenantID, err := s.requireDBAndTenant(ctx)
	if err != nil {
		return err
	}
	id = strings.TrimSpace(id)
	if id == "" {
		return errors.New("profile id is required")
	}
	res := s.db.WithContext(ctx).
		Where("id = ? AND tenant_id = ?", id, tenantID).
		Delete(&types.RetrievalProfile{})
	if res.Error != nil {
		return res.Error
	}
	if res.RowsAffected == 0 {
		return ErrRetrievalProfileNotFound
	}
	return nil
}

func (s *agentProfileService) ListRetrievalProfileRevisions(ctx context.Context, id string) ([]*types.RetrievalProfileRevision, error) {
	tenantID, err := s.requireDBAndTenant(ctx)
	if err != nil {
		return nil, err
	}
	id = strings.TrimSpace(id)
	if id == "" {
		return nil, errors.New("profile id is required")
	}
	var profile types.RetrievalProfile
	if err := s.db.WithContext(ctx).
		Unscoped().
		Where("id = ? AND tenant_id = ?", id, tenantID).
		First(&profile).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, ErrRetrievalProfileNotFound
		}
		return nil, err
	}
	var rows []*types.RetrievalProfileRevision
	if err := s.db.WithContext(ctx).
		Where("profile_id = ?", id).
		Order("revision DESC").
		Find(&rows).Error; err != nil {
		return nil, err
	}
	return rows, nil
}

func (s *agentProfileService) GetRetrievalProfileCurrentRevision(ctx context.Context, tenantID uint64, id string) (*types.RetrievalProfileRevision, error) {
	if s == nil || s.db == nil {
		return nil, errors.New("agent profile storage is not initialized")
	}
	id = strings.TrimSpace(id)
	if id == "" {
		return nil, nil
	}
	var profile types.RetrievalProfile
	if err := s.db.WithContext(ctx).
		Where("id = ? AND tenant_id = ?", id, tenantID).
		First(&profile).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, ErrRetrievalProfileNotFound
		}
		return nil, err
	}
	var rev types.RetrievalProfileRevision
	if err := s.db.WithContext(ctx).
		Where("profile_id = ? AND revision = ?", profile.ID, profile.CurrentRevision).
		First(&rev).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, ErrRetrievalProfileNotFound
		}
		return nil, err
	}
	return &rev, nil
}

// ResolveAgentWithProfiles implements Dual-Read at runtime:
//   - If neither ModelProfileID nor RetrievalProfileID is set (and no pointer overrides are set),
//     it returns the original agent untouched (100% legacy inline compatibility, zero DB overhead).
//   - Otherwise it loads the referenced current revision(s), clones the agent, and merges via the
//     single MergeAgentConfigWithProfiles function.
func (s *agentProfileService) ResolveAgentWithProfiles(
	ctx context.Context,
	tenantID uint64,
	agent *types.CustomAgent,
) (*types.CustomAgent, *types.ModelProfileRevision, *types.RetrievalProfileRevision, error) {
	if agent == nil {
		return nil, nil, nil, nil
	}
	mpID := strings.TrimSpace(agent.Config.ModelProfileID)
	rpID := strings.TrimSpace(agent.Config.RetrievalProfileID)
	hasOverrides := agent.Config.ModelOverride != nil || agent.Config.RetrievalOverride != nil
	if mpID == "" && rpID == "" && !hasOverrides {
		return agent, nil, nil, nil
	}

	effectiveTenantID := tenantID
	if effectiveTenantID == 0 {
		effectiveTenantID = agent.TenantID
	}
	if effectiveTenantID == 0 {
		if tid, ok := types.TenantIDFromContext(ctx); ok {
			effectiveTenantID = tid
		}
	}

	var modelRev *types.ModelProfileRevision
	var retrievalRev *types.RetrievalProfileRevision
	var err error
	if mpID != "" && s != nil && s.db != nil {
		modelRev, err = s.GetModelProfileCurrentRevision(ctx, effectiveTenantID, mpID)
		if err != nil {
			return nil, nil, nil, fmt.Errorf("load model_profile %q: %w", mpID, err)
		}
	}
	if rpID != "" && s != nil && s.db != nil {
		retrievalRev, err = s.GetRetrievalProfileCurrentRevision(ctx, effectiveTenantID, rpID)
		if err != nil {
			return nil, nil, nil, fmt.Errorf("load retrieval_profile %q: %w", rpID, err)
		}
	}

	clone, err := cloneCustomAgent(agent)
	if err != nil {
		return nil, nil, nil, err
	}
	clone.Config = types.MergeAgentConfigWithProfiles(clone.Config, modelRev, retrievalRev)
	return clone, modelRev, retrievalRev, nil
}
