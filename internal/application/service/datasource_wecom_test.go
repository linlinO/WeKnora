package service

import (
	"context"
	"errors"
	"github.com/Tencent/WeKnora/internal/types"
	"github.com/Tencent/WeKnora/internal/types/interfaces"
	"github.com/stretchr/testify/require"
	"mime/multipart"
	"testing"
)

type wecomKnowledgeRepo struct {
	interfaces.KnowledgeRepository
	k   *types.Knowledge
	err error
}

func (r *wecomKnowledgeRepo) FindByDataSourceExternalID(_ context.Context, tenant uint64, kb, ds, external string) (*types.Knowledge, error) {
	return r.k, r.err
}
func (r *wecomKnowledgeRepo) GetKnowledgeByID(context.Context, uint64, string) (*types.Knowledge, error) {
	return r.k, r.err
}

type wecomKnowledgeService struct {
	interfaces.KnowledgeService
	repo               *wecomKnowledgeRepo
	replaced, reparsed int
	replaceErr         error
}

func (s *wecomKnowledgeService) GetRepository() interfaces.KnowledgeRepository { return s.repo }
func (s *wecomKnowledgeService) ReplaceKnowledgeFile(context.Context, string, *multipart.FileHeader, string, map[string]string) (*types.Knowledge, error) {
	s.replaced++
	return s.repo.k, s.replaceErr
}
func (s *wecomKnowledgeService) ReparseKnowledge(context.Context, string, *types.KnowledgeProcessOverrides) (*types.Knowledge, error) {
	s.reparsed++
	s.repo.k.ParseStatus = types.ParseStatusPending
	return s.repo.k, nil
}
func TestWecomUpdatePreservesIdentityAndRetriesFailedUnchangedFile(t *testing.T) {
	k := &types.Knowledge{ID: "same-id", ParseStatus: types.ParseStatusFailed}
	ks := &wecomKnowledgeService{repo: &wecomKnowledgeRepo{k: k}, replaceErr: types.NewDuplicateFileError(k)}
	svc := &DataSourceService{knowledgeService: ks}
	ds := &types.DataSource{ID: "ds", TenantID: 1, KnowledgeBaseID: "kb"}
	item := &types.FetchedItem{ExternalID: "doc", Content: []byte("report"), FileName: "故障报告/月份/report.md"}
	got, action, err := svc.ingestWecomReport(context.Background(), ds, item, nil)
	require.NoError(t, err)
	require.Equal(t, "same-id", got.ID)
	require.Equal(t, "updated", action)
	require.Equal(t, 1, ks.replaced)
	require.Equal(t, 1, ks.reparsed)
	ks.repo.err = errors.New("database unavailable")
	_, _, err = svc.ingestWecomReport(context.Background(), ds, item, nil)
	require.Error(t, err)
	require.Equal(t, 1, ks.replaced, "lookup failure must not write a duplicate")
}
func TestWecomParsingFailureIsNotSuccessfulUpload(t *testing.T) {
	log := &types.SyncLog{ID: "run"}
	repo := &processSyncSyncLogRepo{logs: map[string]*types.SyncLog{log.ID: log}}
	svc := &DataSourceService{syncLogRepo: repo, knowledgeService: &wecomKnowledgeService{repo: &wecomKnowledgeRepo{k: &types.Knowledge{ID: "k", ParseStatus: types.ParseStatusFailed, ErrorMessage: "解析引擎不可用"}}}}
	result := &types.SyncResult{Total: 1, Items: []types.SyncDocumentResult{{KnowledgeID: "k", Action: "created", Status: "parsing", Title: "报告"}}}
	run := &wecomSyncRun{svc: svc, ds: &types.DataSource{TenantID: 1}, log: log, result: result}
	require.NoError(t, run.waitForParsing(context.Background()))
	require.Equal(t, 1, result.Failed)
	require.Zero(t, result.Created)
	require.Equal(t, "failed", result.Items[0].Status)
	require.Contains(t, result.Items[0].Error, "解析引擎")
}
