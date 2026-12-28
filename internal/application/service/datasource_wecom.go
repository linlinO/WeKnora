package service

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/Tencent/WeKnora/internal/datasource"
	"github.com/Tencent/WeKnora/internal/types"
)

// wecomSyncRun keeps per-document progress until the primary index is ready.
// A source read failure never replaces a known-good report.
type wecomSyncRun struct {
	svc    *DataSourceService
	ds     *types.DataSource
	log    *types.SyncLog
	result *types.SyncResult
	tagIDs []string
}

func (r *wecomSyncRun) save(ctx context.Context) error {
	l, v := r.log, r.result
	l.ItemsTotal = v.Total
	l.ItemsCreated = v.Created
	l.ItemsUpdated = v.Updated
	l.ItemsSkipped = v.Skipped
	l.ItemsFailed = v.Failed
	b, e := v.ToJSON()
	if e != nil {
		return e
	}
	l.Result = b
	return r.svc.syncLogRepo.UpdateResult(ctx, l)
}
func (r *wecomSyncRun) Checkpoint(ctx context.Context, _ *types.SyncCursor) error { return r.save(ctx) }
func (r *wecomSyncRun) ReportDiscovery(ctx context.Context, report types.SyncDiscoveryResult) error {
	r.result.Discovery = &report
	return r.save(ctx)
}
func (r *wecomSyncRun) fail(row *types.SyncDocumentResult, err error) {
	row.Status = "failed"
	row.Error = err.Error()
	r.result.Failed++
	recordSyncError(r.result, types.SyncItemError{Title: row.Title, Message: row.Error})
}
func (r *wecomSyncRun) Emit(ctx context.Context, item types.FetchedItem) error {
	if e := ctx.Err(); e != nil {
		return e
	}
	// Stop between files when the source was removed. Pausing affects future runs.
	current, e := r.svc.syncLogRepo.FindByID(ctx, r.log.ID)
	if e != nil {
		return e
	}
	if current.Status == types.SyncLogStatusCanceled {
		return errors.New("同步任务已取消")
	}
	r.result.Stage = "syncing"
	r.result.Total++
	row := types.SyncDocumentResult{ExternalID: item.ExternalID, Title: item.Title, Path: item.FileName, Action: "read", Status: "syncing"}
	r.result.Items = append(r.result.Items, row)
	index := len(r.result.Items) - 1
	if err := r.save(ctx); err != nil {
		return err
	}
	row = r.result.Items[index]
	if item.Metadata["unchanged_by_cursor"] == "true" {
		row.Action = "unchanged"
		row.Status = "unchanged"
		if existing, findErr := r.svc.knowledgeService.GetRepository().FindByDataSourceExternalID(ctx, r.ds.TenantID, r.ds.KnowledgeBaseID, r.ds.ID, item.ExternalID); findErr == nil && existing != nil {
			row.KnowledgeID = existing.ID
		}
		r.result.Skipped++
	} else if msg := item.Metadata["error"]; msg != "" {
		r.fail(&row, errors.New(msg))
	} else if len(item.Content) == 0 {
		r.fail(&row, errors.New("报告正文为空"))
	} else {
		k, action, err := r.svc.ingestWecomReport(withKBActivitySuppressed(ctx), r.ds, &item, r.tagIDs)
		row.Action = action
		if err != nil {
			r.fail(&row, err)
		} else {
			row.KnowledgeID = k.ID
			if action == "unchanged" && reportReady(k) {
				row.Status = "unchanged"
				r.result.Skipped++
			} else {
				row.Status = "parsing"
			}
		}
	}
	r.result.Items[index] = row
	return r.save(ctx)
}
func reportReady(k *types.Knowledge) bool {
	return k != nil && (k.ParseStatus == types.ParseStatusCompleted || k.ParseStatus == types.ParseStatusFinalizing)
}

func (s *DataSourceService) ingestWecomReport(ctx context.Context, ds *types.DataSource, item *types.FetchedItem, tags []string) (*types.Knowledge, string, error) {
	repo := s.knowledgeService.GetRepository()
	existing, err := repo.FindByDataSourceExternalID(ctx, ds.TenantID, ds.KnowledgeBaseID, ds.ID, item.ExternalID)
	if err != nil {
		return nil, "read", fmt.Errorf("查询已有报告失败: %w", err)
	}
	metadata := map[string]string{"external_id": item.ExternalID, "datasource_id": ds.ID, "source_resource_id": item.SourceResourceID}
	for k, v := range item.Metadata {
		metadata[k] = v
	}
	if !item.UpdatedAt.IsZero() {
		metadata["source_updated_at"] = item.UpdatedAt.UTC().Format(time.RFC3339)
	}
	if !item.CreatedAt.IsZero() {
		metadata["source_created_at"] = item.CreatedAt.UTC().Format(time.RFC3339)
	}
	fh, err := bytesToFileHeader(item.Content, item.FileName)
	if err != nil {
		return nil, "read", err
	}
	action := "created"
	var knowledge *types.Knowledge
	if existing != nil {
		action = "updated"
		if existing.ParseStatus == types.ParseStatusPending || existing.ParseStatus == types.ParseStatusProcessing {
			return nil, action, errors.New("已有报告仍在解析，请等待完成后重新同步")
		}
		knowledge, err = s.knowledgeService.ReplaceKnowledgeFile(ctx, existing.ID, fh, item.FileName, metadata)
	} else {
		knowledge, err = s.knowledgeService.CreateKnowledgeFromFile(ctx, ds.KnowledgeBaseID, fh, metadata, nil, item.FileName, tags, types.ConnectorTypeWecomDriveIM, nil)
	}
	var duplicate *types.DuplicateKnowledgeError
	if errors.As(err, &duplicate) {
		if duplicate.Knowledge == nil || existing == nil || duplicate.Knowledge.ID != existing.ID {
			return nil, action, errors.New("知识库中存在相同内容但未关联此同步源，请先确认并关联已有报告")
		}
		knowledge = duplicate.Knowledge
		err = nil
		action = "unchanged"
		if knowledge.ParseStatus == types.ParseStatusFailed || knowledge.ParseStatus == types.ParseStatusCancelled {
			action = "updated"
			knowledge, err = s.knowledgeService.ReparseKnowledge(ctx, knowledge.ID, nil)
		}
	}
	if err != nil {
		return nil, action, fmt.Errorf("报告入库失败: %w", err)
	}
	if knowledge == nil {
		return nil, action, errors.New("报告入库未返回文档 ID")
	}
	return knowledge, action, nil
}

func (r *wecomSyncRun) waitForParsing(ctx context.Context) error {
	r.result.Stage = "parsing"
	if err := r.save(ctx); err != nil {
		return err
	}
	deadline := time.NewTimer(15 * time.Minute)
	defer deadline.Stop()
	ticker := time.NewTicker(3 * time.Second)
	defer ticker.Stop()
	for {
		pending := 0
		for i := range r.result.Items {
			row := &r.result.Items[i]
			if row.Status != "parsing" {
				continue
			}
			k, err := r.svc.knowledgeService.GetRepository().GetKnowledgeByID(ctx, r.ds.TenantID, row.KnowledgeID)
			if err != nil {
				return fmt.Errorf("读取解析进度失败: %w", err)
			}
			if reportReady(k) {
				row.Status = "ready"
				if row.Action == "created" {
					r.result.Created++
				} else if row.Action == "unchanged" {
					r.result.Skipped++
				} else {
					r.result.Updated++
				}
			} else if k == nil || k.ParseStatus == types.ParseStatusFailed || k.ParseStatus == types.ParseStatusCancelled || k.ParseStatus == types.ParseStatusDeleting {
				msg := "报告解析失败，请到文档详情查看解析任务"
				if k != nil && k.ErrorMessage != "" {
					msg = k.ErrorMessage
				}
				r.fail(row, errors.New(msg))
			} else {
				pending++
			}
		}
		if err := r.save(ctx); err != nil {
			return err
		}
		if pending == 0 {
			return nil
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-deadline.C:
			return errors.New("等待解析超过 15 分钟，请查看文档解析进度后重新同步")
		case <-ticker.C:
		}
	}
}
func (s *DataSourceService) processWecomSync(ctx context.Context, connector datasource.Connector, ds *types.DataSource, log *types.SyncLog, cfg *types.DataSourceConfig, payload types.DataSourceSyncPayload, wasPaused bool) error {
	ctx = context.WithValue(ctx, types.TenantIDContextKey, ds.TenantID)
	result := &types.SyncResult{Trigger: payload.Trigger, Stage: "reading"}
	run := &wecomSyncRun{svc: s, ds: ds, log: log, result: result}
	tenant, err := s.tenantRepo.GetTenantByID(ctx, ds.TenantID)
	if err == nil {
		ctx = context.WithValue(ctx, types.TenantInfoContextKey, tenant)
		run.tagIDs = s.resolveAutoTagIDs(ctx, ds)
		err = run.save(ctx)
	}
	var next *types.SyncCursor
	if err == nil {
		stream, ok := connector.(datasource.StreamingConnector)
		if !ok {
			err = errors.New("微盘连接不支持流式同步")
		} else {
			var startCursor *types.SyncCursor
			if !payload.ForceFull {
				startCursor, _ = ds.ParseSyncCursor()
			}
			next, err = stream.FetchStream(ctx, cfg, startCursor, run)
		}
	}
	// Reports already accepted by the parser still need their outcome checked,
	// even when a later source read failed.
	if ctx.Err() == nil {
		if parseErr := run.waitForParsing(ctx); parseErr != nil {
			err = errors.Join(err, parseErr)
		}
	}
	if err != nil {
		for i := range result.Items {
			row := &result.Items[i]
			if row.Status == "parsing" || row.Status == "syncing" {
				run.fail(row, err)
			}
		}
	}
	status := types.SyncLogStatusSuccess
	message := ""
	if err != nil {
		status = types.SyncLogStatusFailed
		message = err.Error()
	} else if result.Failed > 0 {
		status = types.SyncLogStatusPartial
		message = fmt.Sprintf("%d 份报告同步失败，请查看文档明细", result.Failed)
		if result.Failed == result.Total {
			status = types.SyncLogStatusFailed
		}
	}
	result.Stage = "finished"
	if status == types.SyncLogStatusSuccess || status == types.SyncLogStatusPartial {
		if status == types.SyncLogStatusSuccess {
			ds.LastSyncAt = timePtr(time.Now().UTC())
		}
		if next != nil {
			ds.LastSyncCursor, _ = next.ToJSON()
		}
	}
	// Persistence must survive cancellation so a timeout is visible in history.
	finalCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 15*time.Second)
	defer cancel()
	current, e := s.dsRepo.FindByID(finalCtx, ds.ID)
	if e != nil {
		return err
	}
	latest, logErr := s.syncLogRepo.FindByID(finalCtx, log.ID)
	if logErr == nil && latest.Status == types.SyncLogStatusCanceled {
		return nil
	}
	wasPaused = current.Status == types.DataSourceStatusPaused
	resultJSON, _ := result.ToJSON()
	s.updateSyncRunResult(finalCtx, ds, log, result, resultJSON, status, message, wasPaused)
	// A failed run is retried by the next schedule/manual request with a new log.
	return nil
}
