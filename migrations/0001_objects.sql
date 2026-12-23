-- 정의 차이에서 만든 초안(cmd/migrate-gen). 문장을 더할 수 있고 있는 문장은 고치지 않음

CREATE TABLE obj_alert (
    id text PRIMARY KEY,
    source_system text NOT NULL,
    source_version text NOT NULL,
    observed_at timestamptz NOT NULL,
    deleted_at timestamptz,
    markings text[] NOT NULL,
    "fingerprint" text,
    "fired_at" timestamptz,
    "noise_votes" bigint,
    "reactions" jsonb,
    "resolved_at" timestamptz,
    "rule" text,
    "severity" text
);

CREATE TABLE obj_approval (
    id text PRIMARY KEY,
    source_system text NOT NULL,
    source_version text NOT NULL,
    observed_at timestamptz NOT NULL,
    deleted_at timestamptz,
    markings text[] NOT NULL,
    "approver" text,
    "decided_at" timestamptz,
    "decision" text CONSTRAINT obj_approval_decision_check CHECK ("decision" IN ('approve', 'reject')),
    "proposal" text,
    "role_at_decision" text
);

CREATE TABLE obj_bot (
    id text PRIMARY KEY,
    source_system text NOT NULL,
    source_version text NOT NULL,
    observed_at timestamptz NOT NULL,
    deleted_at timestamptz,
    markings text[] NOT NULL,
    "bot_id" text,
    "budget" jsonb,
    "data_scope" text,
    "definition_version" text,
    "enabled" boolean,
    "kind" text,
    "owner_team" text
);

CREATE TABLE obj_bot_run (
    id text PRIMARY KEY,
    source_system text NOT NULL,
    source_version text NOT NULL,
    observed_at timestamptz NOT NULL,
    deleted_at timestamptz,
    markings text[] NOT NULL,
    "bot" text,
    "cost_usd" double precision,
    "execution_status" text,
    "latency_ms" bigint,
    "model" text,
    "prompt_version" text,
    "task_key" text,
    "trace_id" text,
    "trigger" text,
    "unverified" bigint,
    "verified" bigint
);

CREATE TABLE obj_check_run (
    id text PRIMARY KEY,
    source_system text NOT NULL,
    source_version text NOT NULL,
    observed_at timestamptz NOT NULL,
    deleted_at timestamptz,
    markings text[] NOT NULL,
    "attempt" bigint,
    "completed_at" timestamptz,
    "conclusion" text,
    "head_sha" text,
    "name" text,
    "started_at" timestamptz,
    "status" text,
    "workflow_ref" text
);

CREATE TABLE obj_commit (
    id text PRIMARY KEY,
    source_system text NOT NULL,
    source_version text NOT NULL,
    observed_at timestamptz NOT NULL,
    deleted_at timestamptz,
    markings text[] NOT NULL,
    "author_login" text,
    "committed_at" timestamptz,
    "message_title" text,
    "paths_ref" text,
    "sha" text
);

CREATE TABLE obj_deploy (
    id text PRIMARY KEY,
    source_system text NOT NULL,
    source_version text NOT NULL,
    observed_at timestamptz NOT NULL,
    deleted_at timestamptz,
    markings text[] NOT NULL,
    "config_commit" text,
    "env" text,
    "finished_at" timestamptz,
    "image_digest" text,
    "result" text,
    "rolled_back_at" timestamptz,
    "service" text,
    "started_at" timestamptz,
    "version" text
);

CREATE TABLE obj_doc (
    id text PRIMARY KEY,
    source_system text NOT NULL,
    source_version text NOT NULL,
    observed_at timestamptz NOT NULL,
    deleted_at timestamptz,
    markings text[] NOT NULL,
    "canonical" boolean,
    "kind" text CONSTRAINT obj_doc_kind_check CHECK ("kind" IN ('wiki', 'spec', 'plan', 'runbook')),
    "source_hash" text,
    "stale" boolean,
    "title" text,
    "url" text
);

CREATE TABLE obj_endpoint (
    id text PRIMARY KEY,
    source_system text NOT NULL,
    source_version text NOT NULL,
    observed_at timestamptz NOT NULL,
    deleted_at timestamptz,
    markings text[] NOT NULL,
    "error_rate" double precision,
    "method" text,
    "p50_ms_by_hour" jsonb,
    "p99_ms_by_hour" jsonb,
    "req_per_h" double precision,
    "route" text,
    "service" text,
    "slow_hours_14d" bigint
);

CREATE TABLE obj_execution (
    id text PRIMARY KEY,
    source_system text NOT NULL,
    source_version text NOT NULL,
    observed_at timestamptz NOT NULL,
    deleted_at timestamptz,
    markings text[] NOT NULL,
    "envelope_nonce" text,
    "executor_version" text,
    "external_ref" text,
    "proposal" text,
    "readback_ok" boolean,
    "result" text,
    "started_at" timestamptz
);

CREATE TABLE obj_finding (
    id text PRIMARY KEY,
    source_system text NOT NULL,
    source_version text NOT NULL,
    observed_at timestamptz NOT NULL,
    deleted_at timestamptz,
    markings text[] NOT NULL,
    "applied_before_merge" boolean,
    "category" text,
    "label" text CONSTRAINT obj_finding_label_check CHECK ("label" IN ('true_positive', 'severity_overrated', 'false_positive', 'duplicate', 'insufficient_evidence', 'missed')),
    "line" bigint,
    "outdated_7d" boolean,
    "path" text,
    "review_sha" text,
    "rule_id" text,
    "rule_version" text,
    "severity" text,
    "severity_raw" text
);

CREATE TABLE obj_incident (
    id text PRIMARY KEY,
    source_system text NOT NULL,
    source_version text NOT NULL,
    observed_at timestamptz NOT NULL,
    deleted_at timestamptz,
    markings text[] NOT NULL,
    "commander" text,
    "mitigated_at" timestamptz,
    "opened_at" timestamptz,
    "postmortem_ref" text,
    "resolved_at" timestamptz,
    "severity" text,
    "title" text
);

CREATE TABLE obj_ip_block (
    id text PRIMARY KEY,
    source_system text NOT NULL,
    source_version text NOT NULL,
    observed_at timestamptz NOT NULL,
    deleted_at timestamptz,
    markings text[] NOT NULL,
    "applied_at" timestamptz,
    "cidr" text,
    "expires_at" timestamptz,
    "gateway" text,
    "readback_ok" boolean,
    "reason" text,
    "removed_at" timestamptz
);

CREATE TABLE obj_issue (
    id text PRIMARY KEY,
    source_system text NOT NULL,
    source_version text NOT NULL,
    observed_at timestamptz NOT NULL,
    deleted_at timestamptz,
    markings text[] NOT NULL,
    "assignee" text,
    "due" date,
    "key" text,
    "labels" text[],
    "reporter" text,
    "status" text,
    "status_category" text,
    "title" text,
    "tracker" text CONSTRAINT obj_issue_tracker_check CHECK ("tracker" IN ('github', 'jira')),
    "updated_at" timestamptz
);

CREATE TABLE obj_mute (
    id text PRIMARY KEY,
    source_system text NOT NULL,
    source_version text NOT NULL,
    observed_at timestamptz NOT NULL,
    deleted_at timestamptz,
    markings text[] NOT NULL,
    "alert_rule" text,
    "reason" text,
    "scope" text[],
    "until" timestamptz
);

CREATE TABLE obj_outcome (
    id text PRIMARY KEY,
    source_system text NOT NULL,
    source_version text NOT NULL,
    observed_at timestamptz NOT NULL,
    deleted_at timestamptz,
    markings text[] NOT NULL,
    "decided_at" timestamptz,
    "decided_by" text CONSTRAINT obj_outcome_decided_by_check CHECK ("decided_by" IN ('human', 'rule')),
    "kind" text,
    "subject" text,
    "value" jsonb
);

CREATE TABLE obj_person (
    id text PRIMARY KEY,
    source_system text NOT NULL,
    source_version text NOT NULL,
    observed_at timestamptz NOT NULL,
    deleted_at timestamptz,
    markings text[] NOT NULL,
    "active" boolean,
    "display_name" text,
    "github_login" text,
    "jira_account_id" text,
    "slack_user_id" text
);

CREATE TABLE obj_proposal (
    id text PRIMARY KEY,
    source_system text NOT NULL,
    source_version text NOT NULL,
    observed_at timestamptz NOT NULL,
    deleted_at timestamptz,
    markings text[] NOT NULL,
    "action_type" text,
    "action_type_version" text,
    "bound_sha" text,
    "evidence_refs" text[],
    "expires_at" timestamptz,
    "on_behalf_of" text,
    "params" jsonb,
    "reason" text,
    "requested_by" text,
    "status" text
);

CREATE TABLE obj_pull_request (
    id text PRIMARY KEY,
    source_system text NOT NULL,
    source_version text NOT NULL,
    observed_at timestamptz NOT NULL,
    deleted_at timestamptz,
    markings text[] NOT NULL,
    "author" text,
    "base" text,
    "changed_paths_ref" text,
    "closed_at" timestamptz,
    "draft" boolean,
    "head_sha" text,
    "labels" text[],
    "merge_sha" text,
    "merged_at" timestamptz,
    "number" bigint,
    "state" text,
    "title" text
);

CREATE TABLE obj_repo (
    id text PRIMARY KEY,
    source_system text NOT NULL,
    source_version text NOT NULL,
    observed_at timestamptz NOT NULL,
    deleted_at timestamptz,
    markings text[] NOT NULL,
    "archived" boolean,
    "codeowners_sha" text,
    "default_branch" text,
    "full_name" text,
    "topics" text[],
    "visibility" text
);

CREATE TABLE obj_service (
    id text PRIMARY KEY,
    source_system text NOT NULL,
    source_version text NOT NULL,
    observed_at timestamptz NOT NULL,
    deleted_at timestamptz,
    markings text[] NOT NULL,
    "deploy_target" text,
    "name" text,
    "runtime" text,
    "slo_ref" text,
    "tier" bigint
);

CREATE TABLE obj_team (
    id text PRIMARY KEY,
    source_system text NOT NULL,
    source_version text NOT NULL,
    observed_at timestamptz NOT NULL,
    deleted_at timestamptz,
    markings text[] NOT NULL,
    "channel_id" text,
    "name" text,
    "oncall_schedule_ref" text,
    "parent" text,
    "slug" text
);

CREATE TABLE obj_thread (
    id text PRIMARY KEY,
    source_system text NOT NULL,
    source_version text NOT NULL,
    observed_at timestamptz NOT NULL,
    deleted_at timestamptz,
    markings text[] NOT NULL,
    "bot_replies" bigint,
    "channel_id" text,
    "resolved" boolean,
    "started_at" timestamptz,
    "thread_ts" text
);

CREATE TABLE obj_unit (
    id text PRIMARY KEY,
    source_system text NOT NULL,
    source_version text NOT NULL,
    observed_at timestamptz NOT NULL,
    deleted_at timestamptz,
    markings text[] NOT NULL,
    "kind" text,
    "lead" text,
    "name" text
);

CREATE TABLE link_alert_on (
    from_id text NOT NULL,
    to_id text NOT NULL,
    props jsonb NOT NULL DEFAULT '{}',
    source_version text NOT NULL,
    observed_at timestamptz NOT NULL,
    PRIMARY KEY (from_id, to_id)
);

CREATE INDEX link_alert_on_to_id_idx ON link_alert_on (to_id);

CREATE TABLE link_approval_of (
    from_id text NOT NULL,
    to_id text NOT NULL,
    props jsonb NOT NULL DEFAULT '{}',
    source_version text NOT NULL,
    observed_at timestamptz NOT NULL,
    PRIMARY KEY (from_id, to_id)
);

CREATE INDEX link_approval_of_to_id_idx ON link_approval_of (to_id);

CREATE TABLE link_assigned_to (
    from_id text NOT NULL,
    to_id text NOT NULL,
    props jsonb NOT NULL DEFAULT '{}',
    source_version text NOT NULL,
    observed_at timestamptz NOT NULL,
    PRIMARY KEY (from_id, to_id)
);

CREATE INDEX link_assigned_to_to_id_idx ON link_assigned_to (to_id);

CREATE TABLE link_authored (
    from_id text NOT NULL,
    to_id text NOT NULL,
    props jsonb NOT NULL DEFAULT '{}',
    source_version text NOT NULL,
    observed_at timestamptz NOT NULL,
    PRIMARY KEY (from_id, to_id)
);

CREATE INDEX link_authored_to_id_idx ON link_authored (to_id);

CREATE TABLE link_block_for (
    from_id text NOT NULL,
    to_id text NOT NULL,
    props jsonb NOT NULL DEFAULT '{}',
    source_version text NOT NULL,
    observed_at timestamptz NOT NULL,
    PRIMARY KEY (from_id, to_id)
);

CREATE INDEX link_block_for_to_id_idx ON link_block_for (to_id);

CREATE TABLE link_calls (
    from_id text NOT NULL,
    to_id text NOT NULL,
    props jsonb NOT NULL DEFAULT '{}',
    source_version text NOT NULL,
    observed_at timestamptz NOT NULL,
    PRIMARY KEY (from_id, to_id)
);

CREATE INDEX link_calls_to_id_idx ON link_calls (to_id);

CREATE TABLE link_check_for (
    from_id text NOT NULL,
    to_id text NOT NULL,
    props jsonb NOT NULL DEFAULT '{}',
    source_version text NOT NULL,
    observed_at timestamptz NOT NULL,
    PRIMARY KEY (from_id, to_id)
);

CREATE INDEX link_check_for_to_id_idx ON link_check_for (to_id);

CREATE TABLE link_deploy_includes (
    from_id text NOT NULL,
    to_id text NOT NULL,
    props jsonb NOT NULL DEFAULT '{}',
    source_version text NOT NULL,
    observed_at timestamptz NOT NULL,
    PRIMARY KEY (from_id, to_id)
);

CREATE INDEX link_deploy_includes_to_id_idx ON link_deploy_includes (to_id);

CREATE TABLE link_deploy_of (
    from_id text NOT NULL,
    to_id text NOT NULL,
    props jsonb NOT NULL DEFAULT '{}',
    source_version text NOT NULL,
    observed_at timestamptz NOT NULL,
    PRIMARY KEY (from_id, to_id)
);

CREATE INDEX link_deploy_of_to_id_idx ON link_deploy_of (to_id);

CREATE TABLE link_doc_mentions (
    from_id text NOT NULL,
    to_id text NOT NULL,
    props jsonb NOT NULL DEFAULT '{}',
    source_version text NOT NULL,
    observed_at timestamptz NOT NULL,
    PRIMARY KEY (from_id, to_id)
);

CREATE INDEX link_doc_mentions_to_id_idx ON link_doc_mentions (to_id);

CREATE TABLE link_doc_owned_by (
    from_id text NOT NULL,
    to_id text NOT NULL,
    props jsonb NOT NULL DEFAULT '{}',
    source_version text NOT NULL,
    observed_at timestamptz NOT NULL,
    PRIMARY KEY (from_id, to_id)
);

CREATE INDEX link_doc_owned_by_to_id_idx ON link_doc_owned_by (to_id);

CREATE TABLE link_endpoint_of (
    from_id text NOT NULL,
    to_id text NOT NULL,
    props jsonb NOT NULL DEFAULT '{}',
    source_version text NOT NULL,
    observed_at timestamptz NOT NULL,
    PRIMARY KEY (from_id, to_id)
);

CREATE INDEX link_endpoint_of_to_id_idx ON link_endpoint_of (to_id);

CREATE TABLE link_execution_of (
    from_id text NOT NULL,
    to_id text NOT NULL,
    props jsonb NOT NULL DEFAULT '{}',
    source_version text NOT NULL,
    observed_at timestamptz NOT NULL,
    PRIMARY KEY (from_id, to_id)
);

CREATE INDEX link_execution_of_to_id_idx ON link_execution_of (to_id);

CREATE TABLE link_finding_on (
    from_id text NOT NULL,
    to_id text NOT NULL,
    props jsonb NOT NULL DEFAULT '{}',
    source_version text NOT NULL,
    observed_at timestamptz NOT NULL,
    PRIMARY KEY (from_id, to_id)
);

CREATE INDEX link_finding_on_to_id_idx ON link_finding_on (to_id);

CREATE TABLE link_incident_from (
    from_id text NOT NULL,
    to_id text NOT NULL,
    props jsonb NOT NULL DEFAULT '{}',
    source_version text NOT NULL,
    observed_at timestamptz NOT NULL,
    PRIMARY KEY (from_id, to_id)
);

CREATE INDEX link_incident_from_to_id_idx ON link_incident_from (to_id);

CREATE TABLE link_issue_in (
    from_id text NOT NULL,
    to_id text NOT NULL,
    props jsonb NOT NULL DEFAULT '{}',
    source_version text NOT NULL,
    observed_at timestamptz NOT NULL,
    PRIMARY KEY (from_id, to_id)
);

CREATE INDEX link_issue_in_to_id_idx ON link_issue_in (to_id);

CREATE TABLE link_member_of (
    from_id text NOT NULL,
    to_id text NOT NULL,
    props jsonb NOT NULL DEFAULT '{}',
    source_version text NOT NULL,
    observed_at timestamptz NOT NULL,
    PRIMARY KEY (from_id, to_id)
);

CREATE INDEX link_member_of_to_id_idx ON link_member_of (to_id);

CREATE TABLE link_mute_of (
    from_id text NOT NULL,
    to_id text NOT NULL,
    props jsonb NOT NULL DEFAULT '{}',
    source_version text NOT NULL,
    observed_at timestamptz NOT NULL,
    PRIMARY KEY (from_id, to_id)
);

CREATE INDEX link_mute_of_to_id_idx ON link_mute_of (to_id);

CREATE TABLE link_outcome_of (
    from_id text NOT NULL,
    to_id text NOT NULL,
    props jsonb NOT NULL DEFAULT '{}',
    source_version text NOT NULL,
    observed_at timestamptz NOT NULL,
    PRIMARY KEY (from_id, to_id)
);

CREATE INDEX link_outcome_of_to_id_idx ON link_outcome_of (to_id);

CREATE TABLE link_path_owned_by (
    from_id text NOT NULL,
    to_id text NOT NULL,
    props jsonb NOT NULL DEFAULT '{}',
    source_version text NOT NULL,
    observed_at timestamptz NOT NULL,
    PRIMARY KEY (from_id, to_id)
);

CREATE INDEX link_path_owned_by_to_id_idx ON link_path_owned_by (to_id);

CREATE TABLE link_pr_contains (
    from_id text NOT NULL,
    to_id text NOT NULL,
    props jsonb NOT NULL DEFAULT '{}',
    source_version text NOT NULL,
    observed_at timestamptz NOT NULL,
    PRIMARY KEY (from_id, to_id)
);

CREATE INDEX link_pr_contains_to_id_idx ON link_pr_contains (to_id);

CREATE TABLE link_pr_fixes (
    from_id text NOT NULL,
    to_id text NOT NULL,
    props jsonb NOT NULL DEFAULT '{}',
    source_version text NOT NULL,
    observed_at timestamptz NOT NULL,
    PRIMARY KEY (from_id, to_id)
);

CREATE INDEX link_pr_fixes_to_id_idx ON link_pr_fixes (to_id);

CREATE TABLE link_pr_in (
    from_id text NOT NULL,
    to_id text NOT NULL,
    props jsonb NOT NULL DEFAULT '{}',
    source_version text NOT NULL,
    observed_at timestamptz NOT NULL,
    PRIMARY KEY (from_id, to_id)
);

CREATE INDEX link_pr_in_to_id_idx ON link_pr_in (to_id);

CREATE TABLE link_proposal_targets (
    from_id text NOT NULL,
    to_id text NOT NULL,
    props jsonb NOT NULL DEFAULT '{}',
    source_version text NOT NULL,
    observed_at timestamptz NOT NULL,
    PRIMARY KEY (from_id, to_id)
);

CREATE INDEX link_proposal_targets_to_id_idx ON link_proposal_targets (to_id);

CREATE TABLE link_proposed_in (
    from_id text NOT NULL,
    to_id text NOT NULL,
    props jsonb NOT NULL DEFAULT '{}',
    source_version text NOT NULL,
    observed_at timestamptz NOT NULL,
    PRIMARY KEY (from_id, to_id)
);

CREATE INDEX link_proposed_in_to_id_idx ON link_proposed_in (to_id);

CREATE TABLE link_repo_owned_by (
    from_id text NOT NULL,
    to_id text NOT NULL,
    props jsonb NOT NULL DEFAULT '{}',
    source_version text NOT NULL,
    observed_at timestamptz NOT NULL,
    PRIMARY KEY (from_id, to_id)
);

CREATE INDEX link_repo_owned_by_to_id_idx ON link_repo_owned_by (to_id);

CREATE TABLE link_run_of (
    from_id text NOT NULL,
    to_id text NOT NULL,
    props jsonb NOT NULL DEFAULT '{}',
    source_version text NOT NULL,
    observed_at timestamptz NOT NULL,
    PRIMARY KEY (from_id, to_id)
);

CREATE INDEX link_run_of_to_id_idx ON link_run_of (to_id);

CREATE TABLE link_run_on (
    from_id text NOT NULL,
    to_id text NOT NULL,
    props jsonb NOT NULL DEFAULT '{}',
    source_version text NOT NULL,
    observed_at timestamptz NOT NULL,
    PRIMARY KEY (from_id, to_id)
);

CREATE INDEX link_run_on_to_id_idx ON link_run_on (to_id);

CREATE TABLE link_service_in_repo (
    from_id text NOT NULL,
    to_id text NOT NULL,
    props jsonb NOT NULL DEFAULT '{}',
    source_version text NOT NULL,
    observed_at timestamptz NOT NULL,
    PRIMARY KEY (from_id, to_id)
);

CREATE INDEX link_service_in_repo_to_id_idx ON link_service_in_repo (to_id);
