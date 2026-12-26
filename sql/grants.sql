-- 정의에서 만든 권한. 고치지 않고 go run ./cmd/grants-gen > sql/grants.sql로 다시 만듦
-- 이 파일이 바뀌면 같은 내용을 새 번호의 migrations/NNNN_grants.sql로 더함

SELECT attach_history();
SELECT protect_rows();

DO $$
DECLARE
    service_roles text := (SELECT string_agg(quote_ident(rolname), ', ') FROM pg_roles WHERE rolname LIKE 'ontology\_%');
    target regclass;
BEGIN
    FOR target IN
        SELECT oid::regclass FROM pg_class
         WHERE relnamespace = 'public'::regnamespace AND relkind IN ('r', 'p')
           AND (relname ~ '^(obj|link)_' OR relname IN ('proposal_event', 'action_log', 'action_log_head', 'action_ref', 'retention_policy'))
    LOOP
        EXECUTE format('REVOKE ALL ON %s FROM PUBLIC, %s', target, service_roles);
    END LOOP;
END $$;

GRANT SELECT, INSERT (id, proposal, status, refusal, actor, occurred_at) ON proposal_event TO ontology_api;
SELECT keep_policy('proposal_event', 'read', 'FOR ALL TO ontology_api USING (EXISTS (SELECT FROM obj_proposal o WHERE o.id = proposal_event.proposal)) WITH CHECK (true)');

GRANT SELECT ON obj_alert TO ontology_analyst, ontology_api, ontology_derive;
GRANT SELECT,
    INSERT ("deleted_at", "fingerprint", "fired_at", "id", "markings", "noise_votes", "observed_at", "reactions", "resolved_at", "rule", "severity", "source_system", "source_version"),
    UPDATE ("deleted_at", "fingerprint", "fired_at", "markings", "noise_votes", "observed_at", "reactions", "resolved_at", "rule", "severity", "source_system", "source_version")
    ON obj_alert TO ontology_sync_alert;
SELECT keep_policy('obj_alert', 'analyst', 'FOR SELECT TO ontology_analyst USING (markings = ''{}'' AND (EXISTS (SELECT FROM unnest(markings) m WHERE starts_with(m, ''repo:'')) OR id_repo(id) IN (SELECT open_repos()) OR markings_complete(id, markings)))');
SELECT keep_policy('obj_alert', 'api', 'FOR ALL TO ontology_api USING (markings <@ (SELECT passed_markings()) AND (EXISTS (SELECT FROM unnest(markings) m WHERE starts_with(m, ''repo:'')) OR id_repo(id) IN (SELECT open_repos()) OR markings_complete(id, markings))) WITH CHECK (true)');
SELECT keep_policy('obj_alert', 'work', 'FOR ALL TO ontology_derive, ontology_sync_alert USING (true) WITH CHECK (true)');

GRANT SELECT ON obj_approval TO ontology_analyst, ontology_api, ontology_derive;
GRANT INSERT ("approver", "decided_at", "decision", "deleted_at", "id", "markings", "observed_at", "proposal", "role_at_decision", "source_system", "source_version") ON obj_approval TO ontology_api;
SELECT keep_policy('obj_approval', 'analyst', 'FOR SELECT TO ontology_analyst USING (markings = ''{}'' AND (EXISTS (SELECT FROM unnest(markings) m WHERE starts_with(m, ''repo:'')) OR id_repo(id) IN (SELECT open_repos()) OR markings_complete(id, markings)))');
SELECT keep_policy('obj_approval', 'api', 'FOR ALL TO ontology_api USING (markings <@ (SELECT passed_markings()) AND (EXISTS (SELECT FROM unnest(markings) m WHERE starts_with(m, ''repo:'')) OR id_repo(id) IN (SELECT open_repos()) OR markings_complete(id, markings))) WITH CHECK (true)');
SELECT keep_policy('obj_approval', 'work', 'FOR ALL TO ontology_derive USING (true) WITH CHECK (true)');

GRANT SELECT ON obj_bot TO ontology_analyst, ontology_api, ontology_derive;
GRANT SELECT,
    INSERT ("bot_id", "budget", "data_scope", "definition_version", "deleted_at", "enabled", "id", "kind", "markings", "observed_at", "owner_team", "source_system", "source_version"),
    UPDATE ("bot_id", "budget", "data_scope", "definition_version", "deleted_at", "enabled", "kind", "markings", "observed_at", "owner_team", "source_system", "source_version")
    ON obj_bot TO ontology_sync_botdef;
SELECT keep_policy('obj_bot', 'analyst', 'FOR SELECT TO ontology_analyst USING (markings = ''{}'' AND (EXISTS (SELECT FROM unnest(markings) m WHERE starts_with(m, ''repo:'')) OR id_repo(id) IN (SELECT open_repos()) OR markings_complete(id, markings)))');
SELECT keep_policy('obj_bot', 'api', 'FOR ALL TO ontology_api USING (markings <@ (SELECT passed_markings()) AND (EXISTS (SELECT FROM unnest(markings) m WHERE starts_with(m, ''repo:'')) OR id_repo(id) IN (SELECT open_repos()) OR markings_complete(id, markings))) WITH CHECK (true)');
SELECT keep_policy('obj_bot', 'work', 'FOR ALL TO ontology_derive, ontology_sync_botdef USING (true) WITH CHECK (true)');

GRANT SELECT ON obj_bot_run TO ontology_analyst, ontology_api, ontology_derive;
GRANT SELECT,
    INSERT ("bot", "cost_usd", "deleted_at", "execution_status", "id", "latency_ms", "markings", "model", "observed_at", "prompt_version", "source_system", "source_version", "task_key", "trace_id", "trigger", "unverified", "verified"),
    UPDATE ("bot", "cost_usd", "deleted_at", "execution_status", "latency_ms", "markings", "model", "observed_at", "prompt_version", "source_system", "source_version", "task_key", "trace_id", "trigger", "unverified", "verified")
    ON obj_bot_run TO ontology_sync_botrun;
SELECT keep_policy('obj_bot_run', 'analyst', 'FOR SELECT TO ontology_analyst USING (markings = ''{}'' AND (EXISTS (SELECT FROM unnest(markings) m WHERE starts_with(m, ''repo:'')) OR id_repo(id) IN (SELECT open_repos()) OR markings_complete(id, markings)))');
SELECT keep_policy('obj_bot_run', 'api', 'FOR ALL TO ontology_api USING (markings <@ (SELECT passed_markings()) AND (EXISTS (SELECT FROM unnest(markings) m WHERE starts_with(m, ''repo:'')) OR id_repo(id) IN (SELECT open_repos()) OR markings_complete(id, markings))) WITH CHECK (true)');
SELECT keep_policy('obj_bot_run', 'work', 'FOR ALL TO ontology_derive, ontology_sync_botrun USING (true) WITH CHECK (true)');

GRANT SELECT ON obj_check_run TO ontology_analyst, ontology_api, ontology_derive;
GRANT SELECT,
    INSERT ("attempt", "completed_at", "conclusion", "deleted_at", "head_sha", "id", "markings", "name", "observed_at", "source_system", "source_version", "started_at", "status", "workflow_ref"),
    UPDATE ("attempt", "completed_at", "conclusion", "deleted_at", "head_sha", "markings", "name", "observed_at", "source_system", "source_version", "started_at", "status", "workflow_ref")
    ON obj_check_run TO ontology_sync_github;
SELECT keep_policy('obj_check_run', 'analyst', 'FOR SELECT TO ontology_analyst USING (markings = ''{}'' AND (EXISTS (SELECT FROM unnest(markings) m WHERE starts_with(m, ''repo:'')) OR id_repo(id) IN (SELECT open_repos()) OR markings_complete(id, markings)))');
SELECT keep_policy('obj_check_run', 'api', 'FOR ALL TO ontology_api USING (markings <@ (SELECT passed_markings()) AND (EXISTS (SELECT FROM unnest(markings) m WHERE starts_with(m, ''repo:'')) OR id_repo(id) IN (SELECT open_repos()) OR markings_complete(id, markings))) WITH CHECK (true)');
SELECT keep_policy('obj_check_run', 'work', 'FOR ALL TO ontology_derive, ontology_sync_github USING (true) WITH CHECK (true)');

GRANT SELECT ("valid_from", "recorded_at", "committed_at", "deleted_at", "id", "markings", "message_title", "observed_at", "paths_ref", "sha", "source_system", "source_version") ON obj_commit TO ontology_analyst, ontology_api, ontology_derive;
GRANT SELECT,
    INSERT ("author_login", "committed_at", "deleted_at", "id", "markings", "message_title", "observed_at", "paths_ref", "sha", "source_system", "source_version"),
    UPDATE ("author_login", "committed_at", "deleted_at", "markings", "message_title", "observed_at", "paths_ref", "sha", "source_system", "source_version")
    ON obj_commit TO ontology_sync_github;
SELECT keep_policy('obj_commit', 'analyst', 'FOR SELECT TO ontology_analyst USING (markings = ''{}'' AND (EXISTS (SELECT FROM unnest(markings) m WHERE starts_with(m, ''repo:'')) OR id_repo(id) IN (SELECT open_repos()) OR markings_complete(id, markings)))');
SELECT keep_policy('obj_commit', 'api', 'FOR ALL TO ontology_api USING (markings <@ (SELECT passed_markings()) AND (EXISTS (SELECT FROM unnest(markings) m WHERE starts_with(m, ''repo:'')) OR id_repo(id) IN (SELECT open_repos()) OR markings_complete(id, markings))) WITH CHECK (true)');
SELECT keep_policy('obj_commit', 'work', 'FOR ALL TO ontology_derive, ontology_sync_github USING (true) WITH CHECK (true)');

GRANT SELECT ON obj_deploy TO ontology_analyst, ontology_api, ontology_derive;
GRANT SELECT,
    INSERT ("config_commit", "deleted_at", "env", "finished_at", "id", "image_digest", "markings", "observed_at", "result", "rolled_back_at", "service", "source_system", "source_version", "started_at", "version"),
    UPDATE ("config_commit", "deleted_at", "env", "finished_at", "image_digest", "markings", "observed_at", "result", "rolled_back_at", "service", "source_system", "source_version", "started_at", "version")
    ON obj_deploy TO ontology_sync_deploy;
SELECT keep_policy('obj_deploy', 'analyst', 'FOR SELECT TO ontology_analyst USING (markings = ''{}'' AND (EXISTS (SELECT FROM unnest(markings) m WHERE starts_with(m, ''repo:'')) OR id_repo(id) IN (SELECT open_repos()) OR markings_complete(id, markings)))');
SELECT keep_policy('obj_deploy', 'api', 'FOR ALL TO ontology_api USING (markings <@ (SELECT passed_markings()) AND (EXISTS (SELECT FROM unnest(markings) m WHERE starts_with(m, ''repo:'')) OR id_repo(id) IN (SELECT open_repos()) OR markings_complete(id, markings))) WITH CHECK (true)');
SELECT keep_policy('obj_deploy', 'work', 'FOR ALL TO ontology_derive, ontology_sync_deploy USING (true) WITH CHECK (true)');

GRANT SELECT ON obj_doc TO ontology_analyst, ontology_api, ontology_derive;
GRANT UPDATE ("stale") ON obj_doc TO ontology_derive;
GRANT SELECT,
    INSERT ("canonical", "deleted_at", "id", "kind", "markings", "observed_at", "source_hash", "source_system", "source_version", "title", "url"),
    UPDATE ("canonical", "deleted_at", "kind", "markings", "observed_at", "source_hash", "source_system", "source_version", "title", "url")
    ON obj_doc TO ontology_sync_doc;
SELECT keep_policy('obj_doc', 'analyst', 'FOR SELECT TO ontology_analyst USING (markings = ''{}'' AND (EXISTS (SELECT FROM unnest(markings) m WHERE starts_with(m, ''repo:'')) OR id_repo(id) IN (SELECT open_repos()) OR markings_complete(id, markings)))');
SELECT keep_policy('obj_doc', 'api', 'FOR ALL TO ontology_api USING (markings <@ (SELECT passed_markings()) AND (EXISTS (SELECT FROM unnest(markings) m WHERE starts_with(m, ''repo:'')) OR id_repo(id) IN (SELECT open_repos()) OR markings_complete(id, markings))) WITH CHECK (true)');
SELECT keep_policy('obj_doc', 'work', 'FOR ALL TO ontology_derive, ontology_sync_doc USING (true) WITH CHECK (true)');

GRANT SELECT ON obj_endpoint TO ontology_analyst, ontology_api, ontology_derive;
GRANT UPDATE ("p50_ms_by_hour", "p99_ms_by_hour", "slow_hours_14d") ON obj_endpoint TO ontology_derive;
GRANT SELECT,
    INSERT ("deleted_at", "error_rate", "id", "markings", "method", "observed_at", "req_per_h", "route", "service", "source_system", "source_version"),
    UPDATE ("deleted_at", "error_rate", "markings", "method", "observed_at", "req_per_h", "route", "service", "source_system", "source_version")
    ON obj_endpoint TO ontology_sync_ops_board;
SELECT keep_policy('obj_endpoint', 'analyst', 'FOR SELECT TO ontology_analyst USING (markings = ''{}'' AND (EXISTS (SELECT FROM unnest(markings) m WHERE starts_with(m, ''repo:'')) OR id_repo(id) IN (SELECT open_repos()) OR markings_complete(id, markings)))');
SELECT keep_policy('obj_endpoint', 'api', 'FOR ALL TO ontology_api USING (markings <@ (SELECT passed_markings()) AND (EXISTS (SELECT FROM unnest(markings) m WHERE starts_with(m, ''repo:'')) OR id_repo(id) IN (SELECT open_repos()) OR markings_complete(id, markings))) WITH CHECK (true)');
SELECT keep_policy('obj_endpoint', 'work', 'FOR ALL TO ontology_derive, ontology_sync_ops_board USING (true) WITH CHECK (true)');

GRANT SELECT ON obj_execution TO ontology_analyst, ontology_api, ontology_derive;
GRANT INSERT ("deleted_at", "envelope_nonce", "executor_version", "external_ref", "id", "markings", "observed_at", "proposal", "readback_ok", "result", "source_system", "source_version", "started_at") ON obj_execution TO ontology_api;
SELECT keep_policy('obj_execution', 'analyst', 'FOR SELECT TO ontology_analyst USING (markings = ''{}'' AND (EXISTS (SELECT FROM unnest(markings) m WHERE starts_with(m, ''repo:'')) OR id_repo(id) IN (SELECT open_repos()) OR markings_complete(id, markings)))');
SELECT keep_policy('obj_execution', 'api', 'FOR ALL TO ontology_api USING (markings <@ (SELECT passed_markings()) AND (EXISTS (SELECT FROM unnest(markings) m WHERE starts_with(m, ''repo:'')) OR id_repo(id) IN (SELECT open_repos()) OR markings_complete(id, markings))) WITH CHECK (true)');
SELECT keep_policy('obj_execution', 'work', 'FOR ALL TO ontology_derive USING (true) WITH CHECK (true)');

GRANT SELECT ON obj_finding TO ontology_analyst, ontology_api, ontology_derive;
GRANT UPDATE ("label") ON obj_finding TO ontology_api;
GRANT UPDATE ("applied_before_merge", "outdated_7d") ON obj_finding TO ontology_derive;
GRANT SELECT,
    INSERT ("category", "deleted_at", "id", "line", "markings", "observed_at", "path", "review_sha", "rule_id", "rule_version", "severity", "severity_raw", "source_system", "source_version"),
    UPDATE ("category", "deleted_at", "line", "markings", "observed_at", "path", "review_sha", "rule_id", "rule_version", "severity", "severity_raw", "source_system", "source_version")
    ON obj_finding TO ontology_sync_botrun;
SELECT keep_policy('obj_finding', 'analyst', 'FOR SELECT TO ontology_analyst USING (markings = ''{}'' AND (EXISTS (SELECT FROM unnest(markings) m WHERE starts_with(m, ''repo:'')) OR id_repo(id) IN (SELECT open_repos()) OR markings_complete(id, markings)))');
SELECT keep_policy('obj_finding', 'api', 'FOR ALL TO ontology_api USING (markings <@ (SELECT passed_markings()) AND (EXISTS (SELECT FROM unnest(markings) m WHERE starts_with(m, ''repo:'')) OR id_repo(id) IN (SELECT open_repos()) OR markings_complete(id, markings))) WITH CHECK (true)');
SELECT keep_policy('obj_finding', 'work', 'FOR ALL TO ontology_derive, ontology_sync_botrun USING (true) WITH CHECK (true)');

GRANT SELECT ON obj_incident TO ontology_analyst, ontology_api, ontology_derive;
GRANT SELECT,
    INSERT ("commander", "deleted_at", "id", "markings", "mitigated_at", "observed_at", "opened_at", "postmortem_ref", "resolved_at", "severity", "source_system", "source_version", "title"),
    UPDATE ("commander", "deleted_at", "markings", "mitigated_at", "observed_at", "opened_at", "postmortem_ref", "resolved_at", "severity", "source_system", "source_version", "title")
    ON obj_incident TO ontology_sync_incident;
SELECT keep_policy('obj_incident', 'analyst', 'FOR SELECT TO ontology_analyst USING (markings = ''{}'' AND (EXISTS (SELECT FROM unnest(markings) m WHERE starts_with(m, ''repo:'')) OR id_repo(id) IN (SELECT open_repos()) OR markings_complete(id, markings)))');
SELECT keep_policy('obj_incident', 'api', 'FOR ALL TO ontology_api USING (markings <@ (SELECT passed_markings()) AND (EXISTS (SELECT FROM unnest(markings) m WHERE starts_with(m, ''repo:'')) OR id_repo(id) IN (SELECT open_repos()) OR markings_complete(id, markings))) WITH CHECK (true)');
SELECT keep_policy('obj_incident', 'work', 'FOR ALL TO ontology_derive, ontology_sync_incident USING (true) WITH CHECK (true)');

GRANT SELECT ON obj_ip_block TO ontology_analyst, ontology_api, ontology_derive;
GRANT INSERT ("applied_at", "cidr", "deleted_at", "expires_at", "gateway", "id", "markings", "observed_at", "readback_ok", "reason", "removed_at", "source_system", "source_version"),
    UPDATE ("applied_at", "cidr", "deleted_at", "expires_at", "gateway", "markings", "observed_at", "readback_ok", "reason", "removed_at", "source_system", "source_version")
    ON obj_ip_block TO ontology_api;
SELECT keep_policy('obj_ip_block', 'analyst', 'FOR SELECT TO ontology_analyst USING (markings = ''{}'' AND (EXISTS (SELECT FROM unnest(markings) m WHERE starts_with(m, ''repo:'')) OR id_repo(id) IN (SELECT open_repos()) OR markings_complete(id, markings)))');
SELECT keep_policy('obj_ip_block', 'api', 'FOR ALL TO ontology_api USING (markings <@ (SELECT passed_markings()) AND (EXISTS (SELECT FROM unnest(markings) m WHERE starts_with(m, ''repo:'')) OR id_repo(id) IN (SELECT open_repos()) OR markings_complete(id, markings))) WITH CHECK (true)');
SELECT keep_policy('obj_ip_block', 'work', 'FOR ALL TO ontology_derive USING (true) WITH CHECK (true)');

GRANT SELECT ON obj_issue TO ontology_analyst, ontology_api, ontology_derive;
GRANT SELECT,
    INSERT ("assignee", "body_hash", "deleted_at", "due", "id", "key", "labels", "markings", "observed_at", "reporter", "source_system", "source_version", "status", "status_category", "title", "tracker", "updated_at", "url"),
    UPDATE ("assignee", "body_hash", "deleted_at", "due", "key", "labels", "markings", "observed_at", "reporter", "source_system", "source_version", "status", "status_category", "title", "tracker", "updated_at", "url")
    ON obj_issue TO ontology_sync_issue;
SELECT keep_policy('obj_issue', 'analyst', 'FOR SELECT TO ontology_analyst USING (markings = ''{}'' AND (EXISTS (SELECT FROM unnest(markings) m WHERE starts_with(m, ''repo:'')) OR id_repo(id) IN (SELECT open_repos()) OR markings_complete(id, markings)))');
SELECT keep_policy('obj_issue', 'api', 'FOR ALL TO ontology_api USING (markings <@ (SELECT passed_markings()) AND (EXISTS (SELECT FROM unnest(markings) m WHERE starts_with(m, ''repo:'')) OR id_repo(id) IN (SELECT open_repos()) OR markings_complete(id, markings))) WITH CHECK (true)');
SELECT keep_policy('obj_issue', 'work', 'FOR ALL TO ontology_derive, ontology_sync_issue USING (true) WITH CHECK (true)');

GRANT SELECT ON obj_mute TO ontology_analyst, ontology_api, ontology_derive;
GRANT INSERT ("deleted_at", "id", "markings", "observed_at", "reason", "scope", "source_system", "source_version", "until"),
    UPDATE ("deleted_at", "markings", "observed_at", "reason", "scope", "source_system", "source_version", "until")
    ON obj_mute TO ontology_api;
GRANT UPDATE ("alert_rule") ON obj_mute TO ontology_derive;
SELECT keep_policy('obj_mute', 'analyst', 'FOR SELECT TO ontology_analyst USING (markings = ''{}'' AND (EXISTS (SELECT FROM unnest(markings) m WHERE starts_with(m, ''repo:'')) OR id_repo(id) IN (SELECT open_repos()) OR markings_complete(id, markings)))');
SELECT keep_policy('obj_mute', 'api', 'FOR ALL TO ontology_api USING (markings <@ (SELECT passed_markings()) AND (EXISTS (SELECT FROM unnest(markings) m WHERE starts_with(m, ''repo:'')) OR id_repo(id) IN (SELECT open_repos()) OR markings_complete(id, markings))) WITH CHECK (true)');
SELECT keep_policy('obj_mute', 'work', 'FOR ALL TO ontology_derive USING (true) WITH CHECK (true)');

GRANT SELECT ON obj_outcome TO ontology_analyst, ontology_api, ontology_derive;
GRANT INSERT ("decided_at", "decided_by", "deleted_at", "id", "kind", "markings", "observed_at", "source_system", "source_version", "subject", "value") ON obj_outcome TO ontology_api;
SELECT keep_policy('obj_outcome', 'analyst', 'FOR SELECT TO ontology_analyst USING (markings = ''{}'' AND (EXISTS (SELECT FROM unnest(markings) m WHERE starts_with(m, ''repo:'')) OR id_repo(id) IN (SELECT open_repos()) OR markings_complete(id, markings)))');
SELECT keep_policy('obj_outcome', 'api', 'FOR ALL TO ontology_api USING (markings <@ (SELECT passed_markings()) AND (EXISTS (SELECT FROM unnest(markings) m WHERE starts_with(m, ''repo:'')) OR id_repo(id) IN (SELECT open_repos()) OR markings_complete(id, markings))) WITH CHECK (true)');
SELECT keep_policy('obj_outcome', 'work', 'FOR ALL TO ontology_derive USING (true) WITH CHECK (true)');

GRANT SELECT ("valid_from", "active", "deleted_at", "display_name", "id", "markings", "observed_at", "source_system", "source_version") ON obj_person TO ontology_analyst, ontology_api, ontology_derive;
GRANT SELECT,
    INSERT ("active", "deleted_at", "display_name", "github_login", "id", "jira_account_id", "markings", "observed_at", "slack_user_id", "source_system", "source_version"),
    UPDATE ("active", "deleted_at", "display_name", "github_login", "jira_account_id", "markings", "observed_at", "slack_user_id", "source_system", "source_version")
    ON obj_person TO ontology_sync_idp;
SELECT keep_policy('obj_person', 'analyst', 'FOR SELECT TO ontology_analyst USING (markings = ''{}'' AND (EXISTS (SELECT FROM unnest(markings) m WHERE starts_with(m, ''repo:'')) OR id_repo(id) IN (SELECT open_repos()) OR markings_complete(id, markings)))');
SELECT keep_policy('obj_person', 'api', 'FOR ALL TO ontology_api USING (markings <@ (SELECT passed_markings()) AND (EXISTS (SELECT FROM unnest(markings) m WHERE starts_with(m, ''repo:'')) OR id_repo(id) IN (SELECT open_repos()) OR markings_complete(id, markings))) WITH CHECK (true)');
SELECT keep_policy('obj_person', 'work', 'FOR ALL TO ontology_derive, ontology_sync_idp USING (true) WITH CHECK (true)');

GRANT SELECT ON obj_proposal TO ontology_analyst, ontology_api, ontology_derive;
GRANT INSERT ("action_type", "action_type_version", "bound_sha", "deleted_at", "evidence_refs", "expires_at", "id", "markings", "observed_at", "on_behalf_of", "params", "reason", "requested_by", "source_system", "source_version") ON obj_proposal TO ontology_api;
SELECT keep_policy('obj_proposal', 'analyst', 'FOR SELECT TO ontology_analyst USING (markings = ''{}'' AND (EXISTS (SELECT FROM unnest(markings) m WHERE starts_with(m, ''repo:'')) OR id_repo(id) IN (SELECT open_repos()) OR markings_complete(id, markings)))');
SELECT keep_policy('obj_proposal', 'api', 'FOR ALL TO ontology_api USING (markings <@ (SELECT passed_markings()) AND (EXISTS (SELECT FROM unnest(markings) m WHERE starts_with(m, ''repo:'')) OR id_repo(id) IN (SELECT open_repos()) OR markings_complete(id, markings))) WITH CHECK (true)');
SELECT keep_policy('obj_proposal', 'work', 'FOR ALL TO ontology_derive USING (true) WITH CHECK (true)');

GRANT SELECT ("valid_from", "base", "changed_paths_ref", "closed_at", "deleted_at", "draft", "head_sha", "id", "labels", "markings", "merge_sha", "merged_at", "number", "observed_at", "source_system", "source_version", "state", "title") ON obj_pull_request TO ontology_analyst, ontology_api, ontology_derive;
GRANT SELECT,
    INSERT ("author", "base", "changed_paths_ref", "closed_at", "deleted_at", "draft", "head_sha", "id", "labels", "markings", "merge_sha", "merged_at", "number", "observed_at", "source_system", "source_version", "state", "title"),
    UPDATE ("author", "base", "changed_paths_ref", "closed_at", "deleted_at", "draft", "head_sha", "labels", "markings", "merge_sha", "merged_at", "number", "observed_at", "source_system", "source_version", "state", "title")
    ON obj_pull_request TO ontology_sync_github;
SELECT keep_policy('obj_pull_request', 'analyst', 'FOR SELECT TO ontology_analyst USING (markings = ''{}'' AND (EXISTS (SELECT FROM unnest(markings) m WHERE starts_with(m, ''repo:'')) OR id_repo(id) IN (SELECT open_repos()) OR markings_complete(id, markings)))');
SELECT keep_policy('obj_pull_request', 'api', 'FOR ALL TO ontology_api USING (markings <@ (SELECT passed_markings()) AND (EXISTS (SELECT FROM unnest(markings) m WHERE starts_with(m, ''repo:'')) OR id_repo(id) IN (SELECT open_repos()) OR markings_complete(id, markings))) WITH CHECK (true)');
SELECT keep_policy('obj_pull_request', 'work', 'FOR ALL TO ontology_derive, ontology_sync_github USING (true) WITH CHECK (true)');

GRANT SELECT ON obj_repo TO ontology_analyst, ontology_api, ontology_derive;
GRANT SELECT,
    INSERT ("archived", "codeowners_sha", "default_branch", "deleted_at", "full_name", "id", "markings", "observed_at", "source_system", "source_version", "topics", "visibility"),
    UPDATE ("archived", "codeowners_sha", "default_branch", "deleted_at", "full_name", "markings", "observed_at", "source_system", "source_version", "topics", "visibility")
    ON obj_repo TO ontology_sync_github;
SELECT keep_policy('obj_repo', 'analyst', 'FOR SELECT TO ontology_analyst USING (markings = ''{}'' AND (EXISTS (SELECT FROM unnest(markings) m WHERE starts_with(m, ''repo:'')) OR id_repo(id) IN (SELECT open_repos()) OR markings_complete(id, markings)))');
SELECT keep_policy('obj_repo', 'api', 'FOR ALL TO ontology_api USING (markings <@ (SELECT passed_markings()) AND (EXISTS (SELECT FROM unnest(markings) m WHERE starts_with(m, ''repo:'')) OR id_repo(id) IN (SELECT open_repos()) OR markings_complete(id, markings))) WITH CHECK (true)');
SELECT keep_policy('obj_repo', 'work', 'FOR ALL TO ontology_derive, ontology_sync_github USING (true) WITH CHECK (true)');

GRANT SELECT ON obj_service TO ontology_analyst, ontology_api, ontology_derive;
GRANT SELECT,
    INSERT ("deleted_at", "deploy_target", "id", "markings", "name", "observed_at", "runtime", "slo_ref", "source_system", "source_version", "tier"),
    UPDATE ("deleted_at", "deploy_target", "markings", "name", "observed_at", "runtime", "slo_ref", "source_system", "source_version", "tier")
    ON obj_service TO ontology_sync_catalog;
SELECT keep_policy('obj_service', 'analyst', 'FOR SELECT TO ontology_analyst USING (markings = ''{}'' AND (EXISTS (SELECT FROM unnest(markings) m WHERE starts_with(m, ''repo:'')) OR id_repo(id) IN (SELECT open_repos()) OR markings_complete(id, markings)))');
SELECT keep_policy('obj_service', 'api', 'FOR ALL TO ontology_api USING (markings <@ (SELECT passed_markings()) AND (EXISTS (SELECT FROM unnest(markings) m WHERE starts_with(m, ''repo:'')) OR id_repo(id) IN (SELECT open_repos()) OR markings_complete(id, markings))) WITH CHECK (true)');
SELECT keep_policy('obj_service', 'work', 'FOR ALL TO ontology_derive, ontology_sync_catalog USING (true) WITH CHECK (true)');

GRANT SELECT ON obj_team TO ontology_analyst, ontology_api, ontology_derive;
GRANT SELECT,
    INSERT ("channel_id", "deleted_at", "id", "markings", "name", "observed_at", "oncall_schedule_ref", "parent", "slug", "source_system", "source_version"),
    UPDATE ("channel_id", "deleted_at", "markings", "name", "observed_at", "oncall_schedule_ref", "parent", "slug", "source_system", "source_version")
    ON obj_team TO ontology_sync_idp;
SELECT keep_policy('obj_team', 'analyst', 'FOR SELECT TO ontology_analyst USING (markings = ''{}'' AND (EXISTS (SELECT FROM unnest(markings) m WHERE starts_with(m, ''repo:'')) OR id_repo(id) IN (SELECT open_repos()) OR markings_complete(id, markings)))');
SELECT keep_policy('obj_team', 'api', 'FOR ALL TO ontology_api USING (markings <@ (SELECT passed_markings()) AND (EXISTS (SELECT FROM unnest(markings) m WHERE starts_with(m, ''repo:'')) OR id_repo(id) IN (SELECT open_repos()) OR markings_complete(id, markings))) WITH CHECK (true)');
SELECT keep_policy('obj_team', 'work', 'FOR ALL TO ontology_derive, ontology_sync_idp USING (true) WITH CHECK (true)');

GRANT SELECT ON obj_thread TO ontology_analyst, ontology_api, ontology_derive;
GRANT SELECT,
    INSERT ("bot_replies", "channel_id", "deleted_at", "id", "markings", "observed_at", "resolved", "source_system", "source_version", "started_at", "thread_ts"),
    UPDATE ("bot_replies", "channel_id", "deleted_at", "markings", "observed_at", "resolved", "source_system", "source_version", "started_at", "thread_ts")
    ON obj_thread TO ontology_sync_slack;
SELECT keep_policy('obj_thread', 'analyst', 'FOR SELECT TO ontology_analyst USING (markings = ''{}'' AND (EXISTS (SELECT FROM unnest(markings) m WHERE starts_with(m, ''repo:'')) OR id_repo(id) IN (SELECT open_repos()) OR markings_complete(id, markings)))');
SELECT keep_policy('obj_thread', 'api', 'FOR ALL TO ontology_api USING (markings <@ (SELECT passed_markings()) AND (EXISTS (SELECT FROM unnest(markings) m WHERE starts_with(m, ''repo:'')) OR id_repo(id) IN (SELECT open_repos()) OR markings_complete(id, markings))) WITH CHECK (true)');
SELECT keep_policy('obj_thread', 'work', 'FOR ALL TO ontology_derive, ontology_sync_slack USING (true) WITH CHECK (true)');

GRANT SELECT ON obj_unit TO ontology_analyst, ontology_api, ontology_derive;
GRANT SELECT,
    INSERT ("deleted_at", "id", "kind", "lead", "markings", "name", "observed_at", "source_system", "source_version"),
    UPDATE ("deleted_at", "kind", "lead", "markings", "name", "observed_at", "source_system", "source_version")
    ON obj_unit TO ontology_sync_idp;
SELECT keep_policy('obj_unit', 'analyst', 'FOR SELECT TO ontology_analyst USING (markings = ''{}'' AND (EXISTS (SELECT FROM unnest(markings) m WHERE starts_with(m, ''repo:'')) OR id_repo(id) IN (SELECT open_repos()) OR markings_complete(id, markings)))');
SELECT keep_policy('obj_unit', 'api', 'FOR ALL TO ontology_api USING (markings <@ (SELECT passed_markings()) AND (EXISTS (SELECT FROM unnest(markings) m WHERE starts_with(m, ''repo:'')) OR id_repo(id) IN (SELECT open_repos()) OR markings_complete(id, markings))) WITH CHECK (true)');
SELECT keep_policy('obj_unit', 'work', 'FOR ALL TO ontology_derive, ontology_sync_idp USING (true) WITH CHECK (true)');

GRANT SELECT ON link_alert_on TO ontology_analyst, ontology_api, ontology_derive;
GRANT SELECT,
    INSERT ("from_id", "to_id", "props", "source_version", "observed_at"),
    UPDATE ("props", "source_version", "observed_at"),
    DELETE
    ON link_alert_on TO ontology_sync_alert;
SELECT keep_policy('link_alert_on', 'read', 'FOR ALL TO ontology_analyst, ontology_api USING ((EXISTS (SELECT FROM obj_alert o WHERE o.id = link_alert_on.from_id)) AND (EXISTS (SELECT FROM obj_endpoint o WHERE o.id = link_alert_on.to_id) OR EXISTS (SELECT FROM obj_service o WHERE o.id = link_alert_on.to_id))) WITH CHECK (true)');
SELECT keep_policy('link_alert_on', 'work', 'FOR ALL TO ontology_derive, ontology_sync_alert USING (true) WITH CHECK (true)');

GRANT SELECT ON link_approval_of TO ontology_analyst, ontology_api, ontology_derive;
GRANT INSERT ("from_id", "to_id", "props", "source_version", "observed_at") ON link_approval_of TO ontology_api;
SELECT keep_policy('link_approval_of', 'read', 'FOR ALL TO ontology_analyst, ontology_api USING ((EXISTS (SELECT FROM obj_approval o WHERE o.id = link_approval_of.from_id)) AND (EXISTS (SELECT FROM obj_proposal o WHERE o.id = link_approval_of.to_id))) WITH CHECK (true)');
SELECT keep_policy('link_approval_of', 'work', 'FOR ALL TO ontology_derive USING (true) WITH CHECK (true)');

GRANT SELECT ON link_assigned_to TO ontology_analyst, ontology_api, ontology_derive;
GRANT SELECT,
    INSERT ("from_id", "to_id", "props", "source_version", "observed_at"),
    UPDATE ("props", "source_version", "observed_at"),
    DELETE
    ON link_assigned_to TO ontology_sync_issue;
SELECT keep_policy('link_assigned_to', 'read', 'FOR ALL TO ontology_analyst, ontology_api USING ((EXISTS (SELECT FROM obj_issue o WHERE o.id = link_assigned_to.from_id)) AND (EXISTS (SELECT FROM obj_person o WHERE o.id = link_assigned_to.to_id))) WITH CHECK (true)');
SELECT keep_policy('link_assigned_to', 'work', 'FOR ALL TO ontology_derive, ontology_sync_issue USING (true) WITH CHECK (true)');

GRANT SELECT ON link_authored TO ontology_analyst, ontology_api, ontology_derive;
GRANT SELECT,
    INSERT ("from_id", "to_id", "props", "source_version", "observed_at"),
    UPDATE ("props", "source_version", "observed_at"),
    DELETE
    ON link_authored TO ontology_sync_github;
SELECT keep_policy('link_authored', 'read', 'FOR ALL TO ontology_analyst, ontology_api USING ((EXISTS (SELECT FROM obj_person o WHERE o.id = link_authored.from_id)) AND (EXISTS (SELECT FROM obj_commit o WHERE o.id = link_authored.to_id) OR EXISTS (SELECT FROM obj_pull_request o WHERE o.id = link_authored.to_id))) WITH CHECK (true)');
SELECT keep_policy('link_authored', 'work', 'FOR ALL TO ontology_derive, ontology_sync_github USING (true) WITH CHECK (true)');

GRANT SELECT ON link_block_for TO ontology_analyst, ontology_api, ontology_derive;
GRANT INSERT ("from_id", "to_id", "props", "source_version", "observed_at"),
    UPDATE ("props", "source_version", "observed_at"),
    DELETE
    ON link_block_for TO ontology_api;
SELECT keep_policy('link_block_for', 'read', 'FOR ALL TO ontology_analyst, ontology_api USING ((EXISTS (SELECT FROM obj_ip_block o WHERE o.id = link_block_for.from_id)) AND (EXISTS (SELECT FROM obj_alert o WHERE o.id = link_block_for.to_id) OR EXISTS (SELECT FROM obj_incident o WHERE o.id = link_block_for.to_id))) WITH CHECK (true)');
SELECT keep_policy('link_block_for', 'work', 'FOR ALL TO ontology_derive USING (true) WITH CHECK (true)');

GRANT SELECT ON link_calls TO ontology_analyst, ontology_api, ontology_derive;
GRANT SELECT,
    INSERT ("from_id", "to_id", "props", "source_version", "observed_at"),
    UPDATE ("props", "source_version", "observed_at"),
    DELETE
    ON link_calls TO ontology_sync_ops_board;
SELECT keep_policy('link_calls', 'read', 'FOR ALL TO ontology_analyst, ontology_api USING ((EXISTS (SELECT FROM obj_endpoint o WHERE o.id = link_calls.from_id)) AND (EXISTS (SELECT FROM obj_endpoint o WHERE o.id = link_calls.to_id))) WITH CHECK (true)');
SELECT keep_policy('link_calls', 'work', 'FOR ALL TO ontology_derive, ontology_sync_ops_board USING (true) WITH CHECK (true)');

GRANT SELECT ON link_check_for TO ontology_analyst, ontology_api, ontology_derive;
GRANT SELECT,
    INSERT ("from_id", "to_id", "props", "source_version", "observed_at"),
    UPDATE ("props", "source_version", "observed_at"),
    DELETE
    ON link_check_for TO ontology_sync_github;
SELECT keep_policy('link_check_for', 'read', 'FOR ALL TO ontology_analyst, ontology_api USING ((EXISTS (SELECT FROM obj_check_run o WHERE o.id = link_check_for.from_id)) AND (EXISTS (SELECT FROM obj_commit o WHERE o.id = link_check_for.to_id))) WITH CHECK (true)');
SELECT keep_policy('link_check_for', 'work', 'FOR ALL TO ontology_derive, ontology_sync_github USING (true) WITH CHECK (true)');

GRANT SELECT ON link_deploy_includes TO ontology_analyst, ontology_api, ontology_derive;
GRANT SELECT,
    INSERT ("from_id", "to_id", "props", "source_version", "observed_at"),
    UPDATE ("props", "source_version", "observed_at"),
    DELETE
    ON link_deploy_includes TO ontology_sync_deploy;
SELECT keep_policy('link_deploy_includes', 'read', 'FOR ALL TO ontology_analyst, ontology_api USING ((EXISTS (SELECT FROM obj_deploy o WHERE o.id = link_deploy_includes.from_id)) AND (EXISTS (SELECT FROM obj_commit o WHERE o.id = link_deploy_includes.to_id))) WITH CHECK (true)');
SELECT keep_policy('link_deploy_includes', 'work', 'FOR ALL TO ontology_derive, ontology_sync_deploy USING (true) WITH CHECK (true)');

GRANT SELECT ON link_deploy_of TO ontology_analyst, ontology_api, ontology_derive;
GRANT SELECT,
    INSERT ("from_id", "to_id", "props", "source_version", "observed_at"),
    UPDATE ("props", "source_version", "observed_at"),
    DELETE
    ON link_deploy_of TO ontology_sync_deploy;
SELECT keep_policy('link_deploy_of', 'read', 'FOR ALL TO ontology_analyst, ontology_api USING ((EXISTS (SELECT FROM obj_deploy o WHERE o.id = link_deploy_of.from_id)) AND (EXISTS (SELECT FROM obj_service o WHERE o.id = link_deploy_of.to_id))) WITH CHECK (true)');
SELECT keep_policy('link_deploy_of', 'work', 'FOR ALL TO ontology_derive, ontology_sync_deploy USING (true) WITH CHECK (true)');

GRANT SELECT ON link_doc_mentions TO ontology_analyst, ontology_api, ontology_derive;
GRANT SELECT,
    INSERT ("from_id", "to_id", "props", "source_version", "observed_at"),
    UPDATE ("props", "source_version", "observed_at"),
    DELETE
    ON link_doc_mentions TO ontology_sync_doc_extract;
SELECT keep_policy('link_doc_mentions', 'read', 'FOR ALL TO ontology_analyst, ontology_api USING ((EXISTS (SELECT FROM obj_doc o WHERE o.id = link_doc_mentions.from_id)) AND (EXISTS (SELECT FROM obj_endpoint o WHERE o.id = link_doc_mentions.to_id) OR EXISTS (SELECT FROM obj_repo o WHERE o.id = link_doc_mentions.to_id) OR EXISTS (SELECT FROM obj_service o WHERE o.id = link_doc_mentions.to_id))) WITH CHECK (true)');
SELECT keep_policy('link_doc_mentions', 'work', 'FOR ALL TO ontology_derive, ontology_sync_doc_extract USING (true) WITH CHECK (true)');

GRANT SELECT ON link_doc_owned_by TO ontology_analyst, ontology_api, ontology_derive;
GRANT SELECT,
    INSERT ("from_id", "to_id", "props", "source_version", "observed_at"),
    UPDATE ("props", "source_version", "observed_at"),
    DELETE
    ON link_doc_owned_by TO ontology_sync_doc;
SELECT keep_policy('link_doc_owned_by', 'read', 'FOR ALL TO ontology_analyst, ontology_api USING ((EXISTS (SELECT FROM obj_doc o WHERE o.id = link_doc_owned_by.from_id)) AND (EXISTS (SELECT FROM obj_team o WHERE o.id = link_doc_owned_by.to_id))) WITH CHECK (true)');
SELECT keep_policy('link_doc_owned_by', 'work', 'FOR ALL TO ontology_derive, ontology_sync_doc USING (true) WITH CHECK (true)');

GRANT SELECT ON link_endpoint_of TO ontology_analyst, ontology_api, ontology_derive;
GRANT SELECT,
    INSERT ("from_id", "to_id", "props", "source_version", "observed_at"),
    UPDATE ("props", "source_version", "observed_at"),
    DELETE
    ON link_endpoint_of TO ontology_sync_ops_board;
SELECT keep_policy('link_endpoint_of', 'read', 'FOR ALL TO ontology_analyst, ontology_api USING ((EXISTS (SELECT FROM obj_endpoint o WHERE o.id = link_endpoint_of.from_id)) AND (EXISTS (SELECT FROM obj_service o WHERE o.id = link_endpoint_of.to_id))) WITH CHECK (true)');
SELECT keep_policy('link_endpoint_of', 'work', 'FOR ALL TO ontology_derive, ontology_sync_ops_board USING (true) WITH CHECK (true)');

GRANT SELECT ON link_execution_of TO ontology_analyst, ontology_api, ontology_derive;
GRANT INSERT ("from_id", "to_id", "props", "source_version", "observed_at") ON link_execution_of TO ontology_api;
SELECT keep_policy('link_execution_of', 'read', 'FOR ALL TO ontology_analyst, ontology_api USING ((EXISTS (SELECT FROM obj_execution o WHERE o.id = link_execution_of.from_id)) AND (EXISTS (SELECT FROM obj_proposal o WHERE o.id = link_execution_of.to_id))) WITH CHECK (true)');
SELECT keep_policy('link_execution_of', 'work', 'FOR ALL TO ontology_derive USING (true) WITH CHECK (true)');

GRANT SELECT ON link_finding_on TO ontology_analyst, ontology_api, ontology_derive;
GRANT SELECT,
    INSERT ("from_id", "to_id", "props", "source_version", "observed_at"),
    UPDATE ("props", "source_version", "observed_at"),
    DELETE
    ON link_finding_on TO ontology_sync_botrun;
SELECT keep_policy('link_finding_on', 'read', 'FOR ALL TO ontology_analyst, ontology_api USING ((EXISTS (SELECT FROM obj_finding o WHERE o.id = link_finding_on.from_id)) AND (EXISTS (SELECT FROM obj_pull_request o WHERE o.id = link_finding_on.to_id))) WITH CHECK (true)');
SELECT keep_policy('link_finding_on', 'work', 'FOR ALL TO ontology_derive, ontology_sync_botrun USING (true) WITH CHECK (true)');

GRANT SELECT ON link_incident_from TO ontology_analyst, ontology_api, ontology_derive;
GRANT SELECT,
    INSERT ("from_id", "to_id", "props", "source_version", "observed_at"),
    UPDATE ("props", "source_version", "observed_at"),
    DELETE
    ON link_incident_from TO ontology_sync_incident;
SELECT keep_policy('link_incident_from', 'read', 'FOR ALL TO ontology_analyst, ontology_api USING ((EXISTS (SELECT FROM obj_incident o WHERE o.id = link_incident_from.from_id)) AND (EXISTS (SELECT FROM obj_alert o WHERE o.id = link_incident_from.to_id))) WITH CHECK (true)');
SELECT keep_policy('link_incident_from', 'work', 'FOR ALL TO ontology_derive, ontology_sync_incident USING (true) WITH CHECK (true)');

GRANT SELECT ON link_issue_in TO ontology_analyst, ontology_api, ontology_derive;
GRANT SELECT,
    INSERT ("from_id", "to_id", "props", "source_version", "observed_at"),
    UPDATE ("props", "source_version", "observed_at"),
    DELETE
    ON link_issue_in TO ontology_sync_issue;
SELECT keep_policy('link_issue_in', 'read', 'FOR ALL TO ontology_analyst, ontology_api USING ((EXISTS (SELECT FROM obj_issue o WHERE o.id = link_issue_in.from_id)) AND (EXISTS (SELECT FROM obj_repo o WHERE o.id = link_issue_in.to_id))) WITH CHECK (true)');
SELECT keep_policy('link_issue_in', 'work', 'FOR ALL TO ontology_derive, ontology_sync_issue USING (true) WITH CHECK (true)');

GRANT SELECT ON link_member_of TO ontology_analyst, ontology_api, ontology_derive;
GRANT SELECT,
    INSERT ("from_id", "to_id", "props", "source_version", "observed_at"),
    UPDATE ("props", "source_version", "observed_at"),
    DELETE
    ON link_member_of TO ontology_sync_idp;
SELECT keep_policy('link_member_of', 'read', 'FOR ALL TO ontology_analyst, ontology_api USING ((EXISTS (SELECT FROM obj_person o WHERE o.id = link_member_of.from_id) OR EXISTS (SELECT FROM obj_team o WHERE o.id = link_member_of.from_id)) AND (EXISTS (SELECT FROM obj_team o WHERE o.id = link_member_of.to_id) OR EXISTS (SELECT FROM obj_unit o WHERE o.id = link_member_of.to_id))) WITH CHECK (true)');
SELECT keep_policy('link_member_of', 'work', 'FOR ALL TO ontology_derive, ontology_sync_idp USING (true) WITH CHECK (true)');

GRANT SELECT ON link_mute_of TO ontology_analyst, ontology_api, ontology_derive;
GRANT INSERT ("from_id", "to_id", "props", "source_version", "observed_at"),
    UPDATE ("props", "source_version", "observed_at"),
    DELETE
    ON link_mute_of TO ontology_api;
SELECT keep_policy('link_mute_of', 'read', 'FOR ALL TO ontology_analyst, ontology_api USING ((EXISTS (SELECT FROM obj_mute o WHERE o.id = link_mute_of.from_id)) AND (EXISTS (SELECT FROM obj_alert o WHERE o.id = link_mute_of.to_id))) WITH CHECK (true)');
SELECT keep_policy('link_mute_of', 'work', 'FOR ALL TO ontology_derive USING (true) WITH CHECK (true)');

GRANT SELECT ON link_outcome_of TO ontology_analyst, ontology_api, ontology_derive;
GRANT INSERT ("from_id", "to_id", "props", "source_version", "observed_at") ON link_outcome_of TO ontology_api;
SELECT keep_policy('link_outcome_of', 'read', 'FOR ALL TO ontology_analyst, ontology_api USING ((EXISTS (SELECT FROM obj_outcome o WHERE o.id = link_outcome_of.from_id)) AND (EXISTS (SELECT FROM obj_finding o WHERE o.id = link_outcome_of.to_id) OR EXISTS (SELECT FROM obj_proposal o WHERE o.id = link_outcome_of.to_id))) WITH CHECK (true)');
SELECT keep_policy('link_outcome_of', 'work', 'FOR ALL TO ontology_derive USING (true) WITH CHECK (true)');

GRANT SELECT ON link_path_owned_by TO ontology_analyst, ontology_api, ontology_derive;
GRANT SELECT,
    INSERT ("from_id", "to_id", "props", "source_version", "observed_at"),
    UPDATE ("props", "source_version", "observed_at"),
    DELETE
    ON link_path_owned_by TO ontology_sync_github;
SELECT keep_policy('link_path_owned_by', 'read', 'FOR ALL TO ontology_analyst, ontology_api USING ((EXISTS (SELECT FROM obj_repo o WHERE o.id = link_path_owned_by.from_id)) AND (EXISTS (SELECT FROM obj_team o WHERE o.id = link_path_owned_by.to_id))) WITH CHECK (true)');
SELECT keep_policy('link_path_owned_by', 'work', 'FOR ALL TO ontology_derive, ontology_sync_github USING (true) WITH CHECK (true)');

GRANT SELECT ON link_pr_contains TO ontology_analyst, ontology_api, ontology_derive;
GRANT SELECT,
    INSERT ("from_id", "to_id", "props", "source_version", "observed_at"),
    UPDATE ("props", "source_version", "observed_at"),
    DELETE
    ON link_pr_contains TO ontology_sync_github;
SELECT keep_policy('link_pr_contains', 'read', 'FOR ALL TO ontology_analyst, ontology_api USING ((EXISTS (SELECT FROM obj_pull_request o WHERE o.id = link_pr_contains.from_id)) AND (EXISTS (SELECT FROM obj_commit o WHERE o.id = link_pr_contains.to_id))) WITH CHECK (true)');
SELECT keep_policy('link_pr_contains', 'work', 'FOR ALL TO ontology_derive, ontology_sync_github USING (true) WITH CHECK (true)');

GRANT SELECT ON link_pr_fixes TO ontology_analyst, ontology_api, ontology_derive;
GRANT SELECT,
    INSERT ("from_id", "to_id", "props", "source_version", "observed_at"),
    UPDATE ("props", "source_version", "observed_at"),
    DELETE
    ON link_pr_fixes TO ontology_sync_github;
SELECT keep_policy('link_pr_fixes', 'read', 'FOR ALL TO ontology_analyst, ontology_api USING ((EXISTS (SELECT FROM obj_pull_request o WHERE o.id = link_pr_fixes.from_id)) AND (EXISTS (SELECT FROM obj_issue o WHERE o.id = link_pr_fixes.to_id))) WITH CHECK (true)');
SELECT keep_policy('link_pr_fixes', 'work', 'FOR ALL TO ontology_derive, ontology_sync_github USING (true) WITH CHECK (true)');

GRANT SELECT ON link_pr_in TO ontology_analyst, ontology_api, ontology_derive;
GRANT SELECT,
    INSERT ("from_id", "to_id", "props", "source_version", "observed_at"),
    UPDATE ("props", "source_version", "observed_at"),
    DELETE
    ON link_pr_in TO ontology_sync_github;
SELECT keep_policy('link_pr_in', 'read', 'FOR ALL TO ontology_analyst, ontology_api USING ((EXISTS (SELECT FROM obj_pull_request o WHERE o.id = link_pr_in.from_id)) AND (EXISTS (SELECT FROM obj_repo o WHERE o.id = link_pr_in.to_id))) WITH CHECK (true)');
SELECT keep_policy('link_pr_in', 'work', 'FOR ALL TO ontology_derive, ontology_sync_github USING (true) WITH CHECK (true)');

GRANT SELECT ON link_proposal_targets TO ontology_analyst, ontology_api, ontology_derive;
GRANT INSERT ("from_id", "to_id", "props", "source_version", "observed_at") ON link_proposal_targets TO ontology_api;
SELECT keep_policy('link_proposal_targets', 'read', 'FOR ALL TO ontology_analyst, ontology_api USING ((EXISTS (SELECT FROM obj_proposal o WHERE o.id = link_proposal_targets.from_id)) AND (EXISTS (SELECT FROM obj_alert o WHERE o.id = link_proposal_targets.to_id) OR EXISTS (SELECT FROM obj_endpoint o WHERE o.id = link_proposal_targets.to_id) OR EXISTS (SELECT FROM obj_ip_block o WHERE o.id = link_proposal_targets.to_id) OR EXISTS (SELECT FROM obj_issue o WHERE o.id = link_proposal_targets.to_id) OR EXISTS (SELECT FROM obj_mute o WHERE o.id = link_proposal_targets.to_id) OR EXISTS (SELECT FROM obj_pull_request o WHERE o.id = link_proposal_targets.to_id) OR EXISTS (SELECT FROM obj_repo o WHERE o.id = link_proposal_targets.to_id) OR EXISTS (SELECT FROM obj_service o WHERE o.id = link_proposal_targets.to_id))) WITH CHECK (true)');
SELECT keep_policy('link_proposal_targets', 'work', 'FOR ALL TO ontology_derive USING (true) WITH CHECK (true)');

GRANT SELECT ON link_proposed_in TO ontology_analyst, ontology_api, ontology_derive;
GRANT INSERT ("from_id", "to_id", "props", "source_version", "observed_at") ON link_proposed_in TO ontology_api;
SELECT keep_policy('link_proposed_in', 'read', 'FOR ALL TO ontology_analyst, ontology_api USING ((EXISTS (SELECT FROM obj_proposal o WHERE o.id = link_proposed_in.from_id)) AND (EXISTS (SELECT FROM obj_bot_run o WHERE o.id = link_proposed_in.to_id))) WITH CHECK (true)');
SELECT keep_policy('link_proposed_in', 'work', 'FOR ALL TO ontology_derive USING (true) WITH CHECK (true)');

GRANT SELECT ON link_repo_owned_by TO ontology_analyst, ontology_api, ontology_derive;
GRANT SELECT,
    INSERT ("from_id", "to_id", "props", "source_version", "observed_at"),
    UPDATE ("props", "source_version", "observed_at"),
    DELETE
    ON link_repo_owned_by TO ontology_sync_github;
SELECT keep_policy('link_repo_owned_by', 'read', 'FOR ALL TO ontology_analyst, ontology_api USING ((EXISTS (SELECT FROM obj_repo o WHERE o.id = link_repo_owned_by.from_id)) AND (EXISTS (SELECT FROM obj_team o WHERE o.id = link_repo_owned_by.to_id))) WITH CHECK (true)');
SELECT keep_policy('link_repo_owned_by', 'work', 'FOR ALL TO ontology_derive, ontology_sync_github USING (true) WITH CHECK (true)');

GRANT SELECT ON link_run_of TO ontology_analyst, ontology_api, ontology_derive;
GRANT SELECT,
    INSERT ("from_id", "to_id", "props", "source_version", "observed_at"),
    UPDATE ("props", "source_version", "observed_at"),
    DELETE
    ON link_run_of TO ontology_sync_botrun;
SELECT keep_policy('link_run_of', 'read', 'FOR ALL TO ontology_analyst, ontology_api USING ((EXISTS (SELECT FROM obj_bot_run o WHERE o.id = link_run_of.from_id)) AND (EXISTS (SELECT FROM obj_bot o WHERE o.id = link_run_of.to_id))) WITH CHECK (true)');
SELECT keep_policy('link_run_of', 'work', 'FOR ALL TO ontology_derive, ontology_sync_botrun USING (true) WITH CHECK (true)');

GRANT SELECT ON link_run_on TO ontology_analyst, ontology_api, ontology_derive;
GRANT SELECT,
    INSERT ("from_id", "to_id", "props", "source_version", "observed_at"),
    UPDATE ("props", "source_version", "observed_at"),
    DELETE
    ON link_run_on TO ontology_sync_botrun;
SELECT keep_policy('link_run_on', 'read', 'FOR ALL TO ontology_analyst, ontology_api USING ((EXISTS (SELECT FROM obj_bot_run o WHERE o.id = link_run_on.from_id)) AND (EXISTS (SELECT FROM obj_alert o WHERE o.id = link_run_on.to_id) OR EXISTS (SELECT FROM obj_deploy o WHERE o.id = link_run_on.to_id) OR EXISTS (SELECT FROM obj_issue o WHERE o.id = link_run_on.to_id) OR EXISTS (SELECT FROM obj_pull_request o WHERE o.id = link_run_on.to_id) OR EXISTS (SELECT FROM obj_thread o WHERE o.id = link_run_on.to_id))) WITH CHECK (true)');
SELECT keep_policy('link_run_on', 'work', 'FOR ALL TO ontology_derive, ontology_sync_botrun USING (true) WITH CHECK (true)');

GRANT SELECT ON link_service_in_repo TO ontology_analyst, ontology_api, ontology_derive;
GRANT SELECT,
    INSERT ("from_id", "to_id", "props", "source_version", "observed_at"),
    UPDATE ("props", "source_version", "observed_at"),
    DELETE
    ON link_service_in_repo TO ontology_sync_catalog;
SELECT keep_policy('link_service_in_repo', 'read', 'FOR ALL TO ontology_analyst, ontology_api USING ((EXISTS (SELECT FROM obj_service o WHERE o.id = link_service_in_repo.from_id)) AND (EXISTS (SELECT FROM obj_repo o WHERE o.id = link_service_in_repo.to_id))) WITH CHECK (true)');
SELECT keep_policy('link_service_in_repo', 'work', 'FOR ALL TO ontology_derive, ontology_sync_catalog USING (true) WITH CHECK (true)');
