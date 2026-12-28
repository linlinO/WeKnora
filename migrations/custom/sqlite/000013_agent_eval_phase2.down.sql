DROP INDEX IF EXISTS idx_agent_eval_case_results_run;
DROP TABLE IF EXISTS agent_eval_case_results;

DROP INDEX IF EXISTS idx_agent_eval_runs_tenant_config;
DROP INDEX IF EXISTS idx_agent_eval_runs_tenant_agent;
DROP TABLE IF EXISTS agent_eval_runs;

DROP INDEX IF EXISTS idx_evaluation_tasks_tenant_created;
DROP TABLE IF EXISTS evaluation_tasks;
