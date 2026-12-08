"""Self-contained HTML report for analyze.py results (no external assets)."""
import html
import json

PAGE = """<!doctype html><html lang="zh"><head><meta charset="utf-8">
<title>Codex 高 AI 会话占比</title>
<style>
body{font:14px/1.5 -apple-system,BlinkMacSystemFont,"PingFang SC",sans-serif;margin:24px;color:#1f2937}
h1{font-size:20px;margin:0 0 4px}h2{font-size:16px;margin:28px 0 8px}
.muted{color:#6b7280}.cards{display:flex;gap:12px;flex-wrap:wrap;margin:16px 0}
.card{border:1px solid #e5e7eb;border-radius:8px;padding:10px 14px;min-width:150px}
.card b{display:block;font-size:22px}
table{border-collapse:collapse;width:100%}th,td{border-bottom:1px solid #eee;padding:5px 8px;text-align:left}
th{cursor:pointer;background:#f9fafb;position:sticky;top:0}td.n{text-align:right;font-variant-numeric:tabular-nums}
.bar{display:flex;height:10px;width:160px;border-radius:3px;overflow:hidden;background:#f3f4f6}
.h{background:#10b981}.a{background:#f59e0b}.u{background:#9ca3af}
</style></head><body>
<h1>Codex 高 AI 会话占比</h1>
<div class="muted">__RANGE__ · 只统计 Codex 请求 · 每个会话 AI 占比 = 1 − 人触发请求 / 计入的请求；占比 &gt; 50% 记为高 AI 会话。“说不准”不算人。</div>
<div class="cards">__CARDS__</div>
<h2>按用户（点表头排序）</h2>
<table id="users"><thead><tr>__USER_HEAD__</tr></thead><tbody>__USER_ROWS__</tbody></table>
<h2>turn 元数据组合（用来核对分类表）</h2>
<table id="combos"><thead><tr>__COMBO_HEAD__</tr></thead><tbody>__COMBO_ROWS__</tbody></table>
<h2>规则</h2><ol class="muted">
<li>内部辅助调用不计入：thread_source 是 thread_title / composer_predictions / dictation_cleanup / scheduled_setup_advice，或 turn_trigger 是 composer_predictions。</li>
<li>agent 派生线程算 AI：thread_source 是 subagent / agent_forked_thread / agent_created_thread，或带 parent_thread_id / subagent_kind；thread_source 为空且 thread_id ≠ session_id 也算。</li>
<li>其余按 turn_trigger：直接输入、点按钮、立即运行算人；定时任务、GOAL 续跑等算 AI；其余（含无元数据）算说不准。</li>
<li>每个 turn 只有第一个请求可能是人触发，同一 turn 的后续请求算 AI。</li>
</ol>
<script>
document.querySelectorAll("table").forEach(function(t){t.querySelectorAll("th").forEach(function(th,i){
 var asc=false;th.onclick=function(){asc=!asc;var rows=[].slice.call(t.tBodies[0].rows);
 rows.sort(function(a,b){var x=a.cells[i].dataset.v||a.cells[i].textContent,y=b.cells[i].dataset.v||b.cells[i].textContent;
 var nx=parseFloat(x),ny=parseFloat(y);var c=(!isNaN(nx)&&!isNaN(ny))?nx-ny:x.localeCompare(y);return asc?c:-c});
 rows.forEach(function(r){t.tBodies[0].appendChild(r)})}})});
</script></body></html>"""


def _cell(value, numeric=False, sort_value=None):
    attr = f' data-v="{html.escape(str(sort_value))}"' if sort_value is not None else ""
    cls = ' class="n"' if numeric else ""
    return f"<td{cls}{attr}>{html.escape(str(value))}</td>"


def _bar(human, ai, unsure):
    total = max(human + ai + unsure, 1)
    parts = [("h", human), ("a", ai), ("u", unsure)]
    inner = "".join(f'<span class="{c}" style="width:{100 * n / total:.1f}%"></span>' for c, n in parts if n)
    return f'<td><div class="bar" title="人 {human} / AI {ai} / 说不准 {unsure}">{inner}</div></td>'


def write(path, result):
    users = result["users"]
    overall = next((u for u in users if u["user_id"] == "ALL"), None) or {}
    totals = result.get("totals", {})
    cards = [
        ("高 AI 会话占比", f"{overall.get('high_ai_ratio', 0):.1%}"),
        ("会话数", overall.get("sessions", 0)),
        ("说不准算人时", f"{overall.get('high_ai_ratio_if_unsure_human', 0):.1%}"),
        ("请求：人 / AI / 说不准", f"{totals.get('human', 0)} / {totals.get('ai', 0)} / {totals.get('unsure', 0)}"),
        ("不计入 / 无会话", f"{totals.get('excluded', 0)} / {totals.get('no_session', 0)}"),
    ]
    card_html = "".join(f'<div class="card"><span class="muted">{html.escape(k)}</span><b>{html.escape(str(v))}</b></div>' for k, v in cards)
    user_head = "".join(f"<th>{h}</th>" for h in ["用户", "会话", "高 AI 会话", "占比", "说不准算人时", "请求构成", "人", "AI", "说不准"])
    user_rows = "".join(
        "<tr>" + _cell(u["user_id"]) + _cell(u["sessions"], True) + _cell(u["high_ai_sessions"], True)
        + _cell(f"{u['high_ai_ratio']:.1%}", True, u["high_ai_ratio"])
        + _cell(f"{u['high_ai_ratio_if_unsure_human']:.1%}", True, u["high_ai_ratio_if_unsure_human"])
        + _bar(u["human"], u["ai"], u["unsure"])
        + _cell(u["human"], True) + _cell(u["ai"], True) + _cell(u["unsure"], True) + "</tr>"
        for u in users)
    combo_head = "".join(f"<th>{h}</th>" for h in ["客户端", "thread_source", "turn_trigger", "subagent_kind", "request_kind", "请求", "人", "AI", "说不准", "不计入"])
    combo_rows = "".join(
        "<tr>" + "".join(_cell(c[k] or "—") for k in ["client", "thread_source", "turn_trigger", "subagent_kind", "request_kind"])
        + "".join(_cell(c[k], True) for k in ["requests", "human", "ai", "unsure", "excluded"]) + "</tr>"
        for c in result["combinations"])
    days = result.get("days") or ["?"]
    page = (PAGE.replace("__RANGE__", html.escape(f"{days[0]} 至 {days[-1]}（UTC）"))
            .replace("__CARDS__", card_html).replace("__USER_HEAD__", user_head).replace("__USER_ROWS__", user_rows)
            .replace("__COMBO_HEAD__", combo_head).replace("__COMBO_ROWS__", combo_rows))
    with open(path, "w", encoding="utf-8") as fh:
        fh.write(page)


if __name__ == "__main__":
    import sys
    write(sys.argv[2], json.load(open(sys.argv[1])))
