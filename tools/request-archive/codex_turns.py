"""Classify archived Codex requests as human-triggered, AI or unsure.

Rules (agreed 2026-12-07, see the prompt-taxonomy page):
  1. Internal helper calls are excluded: thread_source in EXCLUDED_SOURCES or
     turn_trigger == composer_predictions.
  2. Agent-derived threads are AI: thread_source in AGENT_SOURCES, or a
     parent_thread_id / subagent_kind is present, or thread_source is empty and
     thread_id differs from session_id (sub-agents share the parent's session_id).
  3. Other threads go by turn_trigger: H/B/R (typed, button, run-now) start a human
     turn, A is AI, everything else (including no metadata) is unsure.
  4. Only the first request of a turn can be human; the rest of the turn is AI.
"""

HUMAN_TRIGGERS = {
    # H: typed by a person
    "user", "composer", "edit_user_message", "composer_queue", "composer_queue_run_now",
    "side_chat", "queued_side_chat", "pull_request_review_chat", "send_user_message_async_question",
    "notification_reply", "plan_feedback", "artifact_comment", "avatar_quick_chat", "avatar_follow_up",
    "image_edit", "realtime", "page_composer", "page_prompt", "page_agent_task",
    "page_comment_task_mention", "scheduled_task_reply", "safety_recourse_follow_up",
    # B: a person clicked a button, the app wrote the prompt
    "code_review", "security_scan", "security_remediation", "implement_todo", "plan_implementation",
    "avatar_implement_plan", "chatgpt_handoff", "environment_onboarding", "local_environment_configuration",
    "conversational_onboarding", "conversational_onboarding_revert", "onboarding_checklist",
    "plugin_onboarding", "plugin_suggestion_connected", "plugin_suggestion_declined",
    "pull_request_fix_setup", "slides_outline", "artifact_creation", "visualization_sites_handoff",
    "visualization_repair", "page_action_item", "presence_setup", "scheduled_task_setup",
    "capacity_retry_manual", "environment_setup_retry",
    # R: a person clicked "run now" on a prepared prompt
    "automation_cron_run_now", "automation_heartbeat_run_now",
}

AI_TRIGGERS = {
    "automation_cron_scheduled", "automation_heartbeat_scheduled", "goal", "app_tool_create_thread",
    "app_tool_send_message", "resume_interrupted_task", "app_update_resume", "safety_buffer_retry",
    "capacity_retry_automatic", "persistent_mode", "guardian_review", "guardian_classifier",
    "final_answer_resampling",
}

EXCLUDED_TRIGGERS = {"composer_predictions"}
AGENT_SOURCES = {"subagent", "agent_forked_thread", "agent_created_thread"}
EXCLUDED_SOURCES = {"thread_title", "composer_predictions", "dictation_cleanup", "scheduled_setup_advice"}

HUMAN, AI, UNSURE, EXCLUDED = "human", "ai", "unsure", "excluded"


def is_codex(record):
    """Official Codex client by UA/originator, or a request carrying Codex turn metadata."""
    return bool(record.get("codex_client") or record.get("turn"))


def client_family(record):
    ua = (record.get("user_agent") or "").strip()
    if not ua:
        return record.get("originator") or "(none)"
    if ua.lower().startswith("codex "):
        return ua.split("/", 1)[0]
    return ua.split("/", 1)[0].split(" ", 1)[0]


def turn_start_kind(turn):
    """Kind of the request that starts a turn: HUMAN, AI, UNSURE or EXCLUDED."""
    if not turn:
        return UNSURE
    source = turn.get("thread_source") or ""
    trigger = turn.get("turn_trigger") or ""
    if source in EXCLUDED_SOURCES or trigger in EXCLUDED_TRIGGERS:
        return EXCLUDED
    thread_id, session_id = turn.get("thread_id") or "", turn.get("session_id") or ""
    if (source in AGENT_SOURCES or turn.get("parent_thread_id") or turn.get("subagent_kind")
            or (not source and thread_id and session_id and thread_id != session_id)):
        return AI
    if trigger in HUMAN_TRIGGERS:
        return HUMAN
    if trigger in AI_TRIGGERS:
        return AI
    return UNSURE


def classify(records):
    """Yield (record, label) for records in time order."""
    return classify_rows(records, set())


def classify_rows(records, seen_turns):
    """Yield (record, label). Records must be in time order; label is per request.
    seen_turns carries (user_id, turn_id) across calls, e.g. across day files."""
    for record in records:
        turn = record.get("turn") or {}
        start = turn_start_kind(turn)
        if start == EXCLUDED:
            yield record, EXCLUDED
            continue
        turn_id = turn.get("turn_id")
        if turn_id:
            key = (record.get("user_id"), turn_id)
            first = key not in seen_turns
            seen_turns.add(key)
        else:
            first = True
        if start == HUMAN:
            yield record, HUMAN if first else AI
        elif start == AI:
            yield record, AI
        else:
            # An unsure turn's follow-up requests are still the agent continuing.
            yield record, UNSURE if first else AI
