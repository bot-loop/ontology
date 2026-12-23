-- 정의에서 만든 권한. 고치지 않고 go run ./cmd/grants-gen > sql/grants.sql로 다시 만듦
-- 이 파일이 바뀌면 같은 내용을 새 번호의 migrations/NNNN_grants.sql로 더함

SELECT attach_history();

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

GRANT SELECT ON obj_alert, obj_alert_history TO ontology_api;
GRANT SELECT ON obj_alert TO ontology_derive;
GRANT SELECT,
    INSERT ("deleted_at", "fingerprint", "fired_at", "id", "markings", "noise_votes", "observed_at", "reactions", "resolved_at", "rule", "severity", "source_system", "source_version"),
    UPDATE ("deleted_at", "fingerprint", "fired_at", "markings", "noise_votes", "observed_at", "reactions", "resolved_at", "rule", "severity", "source_system", "source_version")
    ON obj_alert TO ontology_sync_alert;

GRANT SELECT ON obj_approval, obj_approval_history TO ontology_api;
GRANT SELECT ON obj_approval TO ontology_derive;
GRANT INSERT ("approver", "decided_at", "decision", "deleted_at", "id", "markings", "observed_at", "proposal", "role_at_decision", "source_system", "source_version") ON obj_approval TO ontology_api;

GRANT SELECT ON obj_bot, obj_bot_history TO ontology_api;
GRANT SELECT ON obj_bot TO ontology_derive;
GRANT SELECT,
    INSERT ("bot_id", "budget", "data_scope", "definition_version", "deleted_at", "enabled", "id", "kind", "markings", "observed_at", "owner_team", "source_system", "source_version"),
    UPDATE ("bot_id", "budget", "data_scope", "definition_version", "deleted_at", "enabled", "kind", "markings", "observed_at", "owner_team", "source_system", "source_version")
    ON obj_bot TO ontology_sync_botdef;

GRANT SELECT ON obj_bot_run, obj_bot_run_history TO ontology_api;
GRANT SELECT ON obj_bot_run TO ontology_derive;
GRANT SELECT,
    INSERT ("bot", "cost_usd", "deleted_at", "execution_status", "id", "latency_ms", "markings", "model", "observed_at", "prompt_version", "source_system", "source_version", "task_key", "trace_id", "trigger", "unverified", "verified"),
    UPDATE ("bot", "cost_usd", "deleted_at", "execution_status", "latency_ms", "markings", "model", "observed_at", "prompt_version", "source_system", "source_version", "task_key", "trace_id", "trigger", "unverified", "verified")
    ON obj_bot_run TO ontology_sync_botrun;

GRANT SELECT ON obj_check_run, obj_check_run_history TO ontology_api;
GRANT SELECT ON obj_check_run TO ontology_derive;
GRANT SELECT,
    INSERT ("attempt", "completed_at", "conclusion", "deleted_at", "head_sha", "id", "markings", "name", "observed_at", "source_system", "source_version", "started_at", "status", "workflow_ref"),
    UPDATE ("attempt", "completed_at", "conclusion", "deleted_at", "head_sha", "markings", "name", "observed_at", "source_system", "source_version", "started_at", "status", "workflow_ref")
    ON obj_check_run TO ontology_sync_github;

GRANT SELECT ON obj_commit, obj_commit_history TO ontology_api;
GRANT SELECT ON obj_commit TO ontology_derive;
GRANT SELECT,
    INSERT ("author_login", "committed_at", "deleted_at", "id", "markings", "message_title", "observed_at", "paths_ref", "sha", "source_system", "source_version"),
    UPDATE ("author_login", "committed_at", "deleted_at", "markings", "message_title", "observed_at", "paths_ref", "sha", "source_system", "source_version")
    ON obj_commit TO ontology_sync_github;

GRANT SELECT ON obj_deploy, obj_deploy_history TO ontology_api;
GRANT SELECT ON obj_deploy TO ontology_derive;
GRANT SELECT,
    INSERT ("config_commit", "deleted_at", "env", "finished_at", "id", "image_digest", "markings", "observed_at", "result", "rolled_back_at", "service", "source_system", "source_version", "started_at", "version"),
    UPDATE ("config_commit", "deleted_at", "env", "finished_at", "image_digest", "markings", "observed_at", "result", "rolled_back_at", "service", "source_system", "source_version", "started_at", "version")
    ON obj_deploy TO ontology_sync_deploy;

GRANT SELECT ON obj_doc, obj_doc_history TO ontology_api;
GRANT SELECT ON obj_doc TO ontology_derive;
GRANT UPDATE ("stale") ON obj_doc TO ontology_derive;
GRANT SELECT,
    INSERT ("canonical", "deleted_at", "id", "kind", "markings", "observed_at", "source_hash", "source_system", "source_version", "title", "url"),
    UPDATE ("canonical", "deleted_at", "kind", "markings", "observed_at", "source_hash", "source_system", "source_version", "title", "url")
    ON obj_doc TO ontology_sync_doc;

GRANT SELECT ON obj_endpoint, obj_endpoint_history TO ontology_api;
GRANT SELECT ON obj_endpoint TO ontology_derive;
GRANT UPDATE ("p50_ms_by_hour", "p99_ms_by_hour", "slow_hours_14d") ON obj_endpoint TO ontology_derive;
GRANT SELECT,
    INSERT ("deleted_at", "error_rate", "id", "markings", "method", "observed_at", "req_per_h", "route", "service", "source_system", "source_version"),
    UPDATE ("deleted_at", "error_rate", "markings", "method", "observed_at", "req_per_h", "route", "service", "source_system", "source_version")
    ON obj_endpoint TO ontology_sync_ops_board;

GRANT SELECT ON obj_execution, obj_execution_history TO ontology_api;
GRANT SELECT ON obj_execution TO ontology_derive;
GRANT INSERT ("deleted_at", "envelope_nonce", "executor_version", "external_ref", "id", "markings", "observed_at", "proposal", "readback_ok", "result", "source_system", "source_version", "started_at") ON obj_execution TO ontology_api;

GRANT SELECT ON obj_finding, obj_finding_history TO ontology_api;
GRANT SELECT ON obj_finding TO ontology_derive;
GRANT UPDATE ("label") ON obj_finding TO ontology_api;
GRANT UPDATE ("applied_before_merge", "outdated_7d") ON obj_finding TO ontology_derive;
GRANT SELECT,
    INSERT ("category", "deleted_at", "id", "line", "markings", "observed_at", "path", "review_sha", "rule_id", "rule_version", "severity", "severity_raw", "source_system", "source_version"),
    UPDATE ("category", "deleted_at", "line", "markings", "observed_at", "path", "review_sha", "rule_id", "rule_version", "severity", "severity_raw", "source_system", "source_version")
    ON obj_finding TO ontology_sync_botrun;

GRANT SELECT ON obj_incident, obj_incident_history TO ontology_api;
GRANT SELECT ON obj_incident TO ontology_derive;
GRANT SELECT,
    INSERT ("commander", "deleted_at", "id", "markings", "mitigated_at", "observed_at", "opened_at", "postmortem_ref", "resolved_at", "severity", "source_system", "source_version", "title"),
    UPDATE ("commander", "deleted_at", "markings", "mitigated_at", "observed_at", "opened_at", "postmortem_ref", "resolved_at", "severity", "source_system", "source_version", "title")
    ON obj_incident TO ontology_sync_incident;

GRANT SELECT ON obj_ip_block, obj_ip_block_history TO ontology_api;
GRANT SELECT ON obj_ip_block TO ontology_derive;
GRANT INSERT ("applied_at", "cidr", "deleted_at", "expires_at", "gateway", "id", "markings", "observed_at", "readback_ok", "reason", "removed_at", "source_system", "source_version"),
    UPDATE ("applied_at", "cidr", "deleted_at", "expires_at", "gateway", "markings", "observed_at", "readback_ok", "reason", "removed_at", "source_system", "source_version")
    ON obj_ip_block TO ontology_api;

GRANT SELECT ON obj_issue, obj_issue_history TO ontology_api;
GRANT SELECT ON obj_issue TO ontology_derive;
GRANT SELECT,
    INSERT ("assignee", "body_hash", "deleted_at", "due", "id", "key", "labels", "markings", "observed_at", "reporter", "source_system", "source_version", "status", "status_category", "title", "tracker", "updated_at", "url"),
    UPDATE ("assignee", "body_hash", "deleted_at", "due", "key", "labels", "markings", "observed_at", "reporter", "source_system", "source_version", "status", "status_category", "title", "tracker", "updated_at", "url")
    ON obj_issue TO ontology_sync_issue;

GRANT SELECT ON obj_mute, obj_mute_history TO ontology_api;
GRANT SELECT ON obj_mute TO ontology_derive;
GRANT INSERT ("deleted_at", "id", "markings", "observed_at", "reason", "scope", "source_system", "source_version", "until"),
    UPDATE ("deleted_at", "markings", "observed_at", "reason", "scope", "source_system", "source_version", "until")
    ON obj_mute TO ontology_api;
GRANT UPDATE ("alert_rule") ON obj_mute TO ontology_derive;

GRANT SELECT ON obj_outcome, obj_outcome_history TO ontology_api;
GRANT SELECT ON obj_outcome TO ontology_derive;
GRANT INSERT ("decided_at", "decided_by", "deleted_at", "id", "kind", "markings", "observed_at", "source_system", "source_version", "subject", "value") ON obj_outcome TO ontology_api;

GRANT SELECT ON obj_person, obj_person_history TO ontology_api;
GRANT SELECT ("valid_from", "active", "deleted_at", "display_name", "id", "markings", "observed_at", "source_system", "source_version") ON obj_person TO ontology_derive;
GRANT SELECT,
    INSERT ("active", "deleted_at", "display_name", "github_login", "id", "jira_account_id", "markings", "observed_at", "slack_user_id", "source_system", "source_version"),
    UPDATE ("active", "deleted_at", "display_name", "github_login", "jira_account_id", "markings", "observed_at", "slack_user_id", "source_system", "source_version")
    ON obj_person TO ontology_sync_idp;

GRANT SELECT ON obj_proposal, obj_proposal_history TO ontology_api;
GRANT SELECT ON obj_proposal TO ontology_derive;
GRANT INSERT ("action_type", "action_type_version", "bound_sha", "deleted_at", "evidence_refs", "expires_at", "id", "markings", "observed_at", "on_behalf_of", "params", "reason", "requested_by", "source_system", "source_version") ON obj_proposal TO ontology_api;

GRANT SELECT ON obj_pull_request, obj_pull_request_history TO ontology_api;
GRANT SELECT ON obj_pull_request TO ontology_derive;
GRANT SELECT,
    INSERT ("author", "base", "changed_paths_ref", "closed_at", "deleted_at", "draft", "head_sha", "id", "labels", "markings", "merge_sha", "merged_at", "number", "observed_at", "source_system", "source_version", "state", "title"),
    UPDATE ("author", "base", "changed_paths_ref", "closed_at", "deleted_at", "draft", "head_sha", "labels", "markings", "merge_sha", "merged_at", "number", "observed_at", "source_system", "source_version", "state", "title")
    ON obj_pull_request TO ontology_sync_github;

GRANT SELECT ON obj_repo, obj_repo_history TO ontology_api;
GRANT SELECT ON obj_repo TO ontology_derive;
GRANT SELECT,
    INSERT ("archived", "codeowners_sha", "default_branch", "deleted_at", "full_name", "id", "markings", "observed_at", "source_system", "source_version", "topics", "visibility"),
    UPDATE ("archived", "codeowners_sha", "default_branch", "deleted_at", "full_name", "markings", "observed_at", "source_system", "source_version", "topics", "visibility")
    ON obj_repo TO ontology_sync_github;

GRANT SELECT ON obj_service, obj_service_history TO ontology_api;
GRANT SELECT ON obj_service TO ontology_derive;
GRANT SELECT,
    INSERT ("deleted_at", "deploy_target", "id", "markings", "name", "observed_at", "runtime", "slo_ref", "source_system", "source_version", "tier"),
    UPDATE ("deleted_at", "deploy_target", "markings", "name", "observed_at", "runtime", "slo_ref", "source_system", "source_version", "tier")
    ON obj_service TO ontology_sync_catalog;

GRANT SELECT ON obj_team, obj_team_history TO ontology_api;
GRANT SELECT ON obj_team TO ontology_derive;
GRANT SELECT,
    INSERT ("channel_id", "deleted_at", "id", "markings", "name", "observed_at", "oncall_schedule_ref", "parent", "slug", "source_system", "source_version"),
    UPDATE ("channel_id", "deleted_at", "markings", "name", "observed_at", "oncall_schedule_ref", "parent", "slug", "source_system", "source_version")
    ON obj_team TO ontology_sync_idp;

GRANT SELECT ON obj_thread, obj_thread_history TO ontology_api;
GRANT SELECT ON obj_thread TO ontology_derive;
GRANT SELECT,
    INSERT ("bot_replies", "channel_id", "deleted_at", "id", "markings", "observed_at", "resolved", "source_system", "source_version", "started_at", "thread_ts"),
    UPDATE ("bot_replies", "channel_id", "deleted_at", "markings", "observed_at", "resolved", "source_system", "source_version", "started_at", "thread_ts")
    ON obj_thread TO ontology_sync_slack;

GRANT SELECT ON obj_unit, obj_unit_history TO ontology_api;
GRANT SELECT ON obj_unit TO ontology_derive;
GRANT SELECT,
    INSERT ("deleted_at", "id", "kind", "lead", "markings", "name", "observed_at", "source_system", "source_version"),
    UPDATE ("deleted_at", "kind", "lead", "markings", "name", "observed_at", "source_system", "source_version")
    ON obj_unit TO ontology_sync_idp;

GRANT SELECT ON link_alert_on, link_alert_on_history TO ontology_api;
GRANT SELECT ON link_alert_on TO ontology_derive;
GRANT SELECT,
    INSERT ("from_id", "to_id", "props", "source_version", "observed_at"),
    UPDATE ("props", "source_version", "observed_at"),
    DELETE
    ON link_alert_on TO ontology_sync_alert;

GRANT SELECT ON link_approval_of, link_approval_of_history TO ontology_api;
GRANT SELECT ON link_approval_of TO ontology_derive;
GRANT INSERT ("from_id", "to_id", "props", "source_version", "observed_at") ON link_approval_of TO ontology_api;

GRANT SELECT ON link_assigned_to, link_assigned_to_history TO ontology_api;
GRANT SELECT ON link_assigned_to TO ontology_derive;
GRANT SELECT,
    INSERT ("from_id", "to_id", "props", "source_version", "observed_at"),
    UPDATE ("props", "source_version", "observed_at"),
    DELETE
    ON link_assigned_to TO ontology_sync_issue;

GRANT SELECT ON link_authored, link_authored_history TO ontology_api;
GRANT SELECT ON link_authored TO ontology_derive;
GRANT SELECT,
    INSERT ("from_id", "to_id", "props", "source_version", "observed_at"),
    UPDATE ("props", "source_version", "observed_at"),
    DELETE
    ON link_authored TO ontology_sync_github;

GRANT SELECT ON link_block_for, link_block_for_history TO ontology_api;
GRANT SELECT ON link_block_for TO ontology_derive;
GRANT INSERT ("from_id", "to_id", "props", "source_version", "observed_at"),
    UPDATE ("props", "source_version", "observed_at"),
    DELETE
    ON link_block_for TO ontology_api;

GRANT SELECT ON link_calls, link_calls_history TO ontology_api;
GRANT SELECT ON link_calls TO ontology_derive;
GRANT SELECT,
    INSERT ("from_id", "to_id", "props", "source_version", "observed_at"),
    UPDATE ("props", "source_version", "observed_at"),
    DELETE
    ON link_calls TO ontology_sync_ops_board;

GRANT SELECT ON link_check_for, link_check_for_history TO ontology_api;
GRANT SELECT ON link_check_for TO ontology_derive;
GRANT SELECT,
    INSERT ("from_id", "to_id", "props", "source_version", "observed_at"),
    UPDATE ("props", "source_version", "observed_at"),
    DELETE
    ON link_check_for TO ontology_sync_github;

GRANT SELECT ON link_deploy_includes, link_deploy_includes_history TO ontology_api;
GRANT SELECT ON link_deploy_includes TO ontology_derive;
GRANT SELECT,
    INSERT ("from_id", "to_id", "props", "source_version", "observed_at"),
    UPDATE ("props", "source_version", "observed_at"),
    DELETE
    ON link_deploy_includes TO ontology_sync_deploy;

GRANT SELECT ON link_deploy_of, link_deploy_of_history TO ontology_api;
GRANT SELECT ON link_deploy_of TO ontology_derive;
GRANT SELECT,
    INSERT ("from_id", "to_id", "props", "source_version", "observed_at"),
    UPDATE ("props", "source_version", "observed_at"),
    DELETE
    ON link_deploy_of TO ontology_sync_deploy;

GRANT SELECT ON link_doc_mentions, link_doc_mentions_history TO ontology_api;
GRANT SELECT ON link_doc_mentions TO ontology_derive;
GRANT SELECT,
    INSERT ("from_id", "to_id", "props", "source_version", "observed_at"),
    UPDATE ("props", "source_version", "observed_at"),
    DELETE
    ON link_doc_mentions TO ontology_sync_doc_extract;

GRANT SELECT ON link_doc_owned_by, link_doc_owned_by_history TO ontology_api;
GRANT SELECT ON link_doc_owned_by TO ontology_derive;
GRANT SELECT,
    INSERT ("from_id", "to_id", "props", "source_version", "observed_at"),
    UPDATE ("props", "source_version", "observed_at"),
    DELETE
    ON link_doc_owned_by TO ontology_sync_doc;

GRANT SELECT ON link_endpoint_of, link_endpoint_of_history TO ontology_api;
GRANT SELECT ON link_endpoint_of TO ontology_derive;
GRANT SELECT,
    INSERT ("from_id", "to_id", "props", "source_version", "observed_at"),
    UPDATE ("props", "source_version", "observed_at"),
    DELETE
    ON link_endpoint_of TO ontology_sync_ops_board;

GRANT SELECT ON link_execution_of, link_execution_of_history TO ontology_api;
GRANT SELECT ON link_execution_of TO ontology_derive;
GRANT INSERT ("from_id", "to_id", "props", "source_version", "observed_at") ON link_execution_of TO ontology_api;

GRANT SELECT ON link_finding_on, link_finding_on_history TO ontology_api;
GRANT SELECT ON link_finding_on TO ontology_derive;
GRANT SELECT,
    INSERT ("from_id", "to_id", "props", "source_version", "observed_at"),
    UPDATE ("props", "source_version", "observed_at"),
    DELETE
    ON link_finding_on TO ontology_sync_botrun;

GRANT SELECT ON link_incident_from, link_incident_from_history TO ontology_api;
GRANT SELECT ON link_incident_from TO ontology_derive;
GRANT SELECT,
    INSERT ("from_id", "to_id", "props", "source_version", "observed_at"),
    UPDATE ("props", "source_version", "observed_at"),
    DELETE
    ON link_incident_from TO ontology_sync_incident;

GRANT SELECT ON link_issue_in, link_issue_in_history TO ontology_api;
GRANT SELECT ON link_issue_in TO ontology_derive;
GRANT SELECT,
    INSERT ("from_id", "to_id", "props", "source_version", "observed_at"),
    UPDATE ("props", "source_version", "observed_at"),
    DELETE
    ON link_issue_in TO ontology_sync_issue;

GRANT SELECT ON link_member_of, link_member_of_history TO ontology_api;
GRANT SELECT ON link_member_of TO ontology_derive;
GRANT SELECT,
    INSERT ("from_id", "to_id", "props", "source_version", "observed_at"),
    UPDATE ("props", "source_version", "observed_at"),
    DELETE
    ON link_member_of TO ontology_sync_idp;

GRANT SELECT ON link_mute_of, link_mute_of_history TO ontology_api;
GRANT SELECT ON link_mute_of TO ontology_derive;
GRANT INSERT ("from_id", "to_id", "props", "source_version", "observed_at"),
    UPDATE ("props", "source_version", "observed_at"),
    DELETE
    ON link_mute_of TO ontology_api;

GRANT SELECT ON link_outcome_of, link_outcome_of_history TO ontology_api;
GRANT SELECT ON link_outcome_of TO ontology_derive;
GRANT INSERT ("from_id", "to_id", "props", "source_version", "observed_at") ON link_outcome_of TO ontology_api;

GRANT SELECT ON link_path_owned_by, link_path_owned_by_history TO ontology_api;
GRANT SELECT ON link_path_owned_by TO ontology_derive;
GRANT SELECT,
    INSERT ("from_id", "to_id", "props", "source_version", "observed_at"),
    UPDATE ("props", "source_version", "observed_at"),
    DELETE
    ON link_path_owned_by TO ontology_sync_github;

GRANT SELECT ON link_pr_contains, link_pr_contains_history TO ontology_api;
GRANT SELECT ON link_pr_contains TO ontology_derive;
GRANT SELECT,
    INSERT ("from_id", "to_id", "props", "source_version", "observed_at"),
    UPDATE ("props", "source_version", "observed_at"),
    DELETE
    ON link_pr_contains TO ontology_sync_github;

GRANT SELECT ON link_pr_fixes, link_pr_fixes_history TO ontology_api;
GRANT SELECT ON link_pr_fixes TO ontology_derive;
GRANT SELECT,
    INSERT ("from_id", "to_id", "props", "source_version", "observed_at"),
    UPDATE ("props", "source_version", "observed_at"),
    DELETE
    ON link_pr_fixes TO ontology_sync_github;

GRANT SELECT ON link_pr_in, link_pr_in_history TO ontology_api;
GRANT SELECT ON link_pr_in TO ontology_derive;
GRANT SELECT,
    INSERT ("from_id", "to_id", "props", "source_version", "observed_at"),
    UPDATE ("props", "source_version", "observed_at"),
    DELETE
    ON link_pr_in TO ontology_sync_github;

GRANT SELECT ON link_proposal_targets, link_proposal_targets_history TO ontology_api;
GRANT SELECT ON link_proposal_targets TO ontology_derive;
GRANT INSERT ("from_id", "to_id", "props", "source_version", "observed_at") ON link_proposal_targets TO ontology_api;

GRANT SELECT ON link_proposed_in, link_proposed_in_history TO ontology_api;
GRANT SELECT ON link_proposed_in TO ontology_derive;
GRANT INSERT ("from_id", "to_id", "props", "source_version", "observed_at") ON link_proposed_in TO ontology_api;

GRANT SELECT ON link_repo_owned_by, link_repo_owned_by_history TO ontology_api;
GRANT SELECT ON link_repo_owned_by TO ontology_derive;
GRANT SELECT,
    INSERT ("from_id", "to_id", "props", "source_version", "observed_at"),
    UPDATE ("props", "source_version", "observed_at"),
    DELETE
    ON link_repo_owned_by TO ontology_sync_github;

GRANT SELECT ON link_run_of, link_run_of_history TO ontology_api;
GRANT SELECT ON link_run_of TO ontology_derive;
GRANT SELECT,
    INSERT ("from_id", "to_id", "props", "source_version", "observed_at"),
    UPDATE ("props", "source_version", "observed_at"),
    DELETE
    ON link_run_of TO ontology_sync_botrun;

GRANT SELECT ON link_run_on, link_run_on_history TO ontology_api;
GRANT SELECT ON link_run_on TO ontology_derive;
GRANT SELECT,
    INSERT ("from_id", "to_id", "props", "source_version", "observed_at"),
    UPDATE ("props", "source_version", "observed_at"),
    DELETE
    ON link_run_on TO ontology_sync_botrun;

GRANT SELECT ON link_service_in_repo, link_service_in_repo_history TO ontology_api;
GRANT SELECT ON link_service_in_repo TO ontology_derive;
GRANT SELECT,
    INSERT ("from_id", "to_id", "props", "source_version", "observed_at"),
    UPDATE ("props", "source_version", "observed_at"),
    DELETE
    ON link_service_in_repo TO ontology_sync_catalog;
