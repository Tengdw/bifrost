import { requestFailureLabels } from "../../shared/requestFailureLabels";
import type { ReactNode } from "react";
import type {
  CollectionDiagnostics,
  CollectionRun,
} from "../../api/collectionDiagnostics";
import { displayTime } from "../../shared/displayTime";
import { scopeLabel } from "../../shared/accountScopes";
import { CollectionChip } from "./CollectionLayout";
import "./collection-diagnostics.css";

const states = new Map([
  ["queued", "等待请求"],
  ["requesting", "请求中"],
  ["running", "运行中"],
  ["waiting", "等待重试"],
  ["awaiting_probe", "等待恢复探测"],
  ["probing", "恢复探测中"],
  ["rate_limited", "限频中"],
  ["exchange_banned", "封禁冷却中"],
  ["circuit_open", "熔断冷却中"],
  ["succeeded", "执行成功"],
  ["failed", "执行失败"],
  ["partial", "部分完成"],
  ["interrupted", "执行中断"],
  ["skipped", "已跳过"],
  ["pending", "待回补"],
  ["complete", "本轮检查完成"],
  ["idle", "等待检查"],
  ["disabled", "未启用"],
]);
const reasons = new Map([
  ["wallet_failed", "钱包采集失败"],
  ["wallet_incomplete", "本次钱包数据不完整"],
  ["wallet_interrupted", "本次钱包任务未完成"],
  ["wallet_write_failed", "钱包结果保存失败"],
  ["no_eligible_market_quote", "缺少合格行情"],
  ["no_eligible_usd_conversion", "缺少合格美元汇率"],
  ["no_eligible_equity_quote", "缺少合格股票行情"],
  ["legacy_usd_quote_unavailable", "历史美元报价不可用"],
  ["price_source_failed", "行情来源不可用"],
  ["price_source_timeout", "行情请求超时"],
  ["price_source_permission_denied", "行情来源权限不足"],
  ["equity_session_unverified", "无法核实行情时段"],
  ["equity_session_no_trades", "本时段尚无成交"],
  ["price_write_failed", "行情保存失败"],
  ["service_restarted", "服务重启"],
  ["scheduler_reconnected", "调度连接恢复，原行情任务未完成"],
  ["closing_prices_unavailable", "仍有日终行情待补"],
]);

export function reasonLabel(code: string) {
  return (
    requestFailureLabels.get(code) ??
    reasons.get(code) ??
    (code ? "执行出现异常" : "—")
  );
}

function Time({ value }: { value: string | null }) {
  return value ? (
    <time dateTime={value}>{displayTime(value)}</time>
  ) : (
    <span aria-label="未知">—</span>
  );
}

function Metric({ label, children }: { label: string; children: ReactNode }) {
  return (
    <div>
      <dt>{label}</dt>
      <dd>{children}</dd>
    </div>
  );
}

function TaskCard({
  title,
  run,
  children,
}: {
  title: string;
  run: CollectionRun;
  children?: ReactNode;
}) {
  const good = run.state === "succeeded" || run.state === "complete";
  const bad = [
    "failed",
    "interrupted",
    "exchange_banned",
    "circuit_open",
  ].includes(run.state);
  return (
    <article className="collection-diagnostic-task">
      <header>
        <h4>{title}</h4>
        <CollectionChip tone={good ? "good" : bad ? "bad" : "info"}>
          {states.get(run.state) ?? "未知状态"}
        </CollectionChip>
      </header>
      <dl>
        <Metric label="最近执行">
          <Time value={run.lastExecutedAt} />
        </Metric>
        <Metric label="最近成功">
          <Time value={run.lastSuccessAt} />
        </Metric>
        <Metric label="耗时">
          {run.durationMs === null ? "—" : run.durationMs + " ms"}
        </Metric>
        <Metric label="连续失败">{run.consecutiveFailures}</Metric>
        <Metric label="重试次数">{run.retryCount ?? "—"}</Metric>
        <Metric label="下次重试">
          <Time value={run.nextRetryAt} />
        </Metric>
        <Metric label="原因">{reasonLabel(run.reason)}</Metric>
        {children}
      </dl>
    </article>
  );
}

function DiagnosticGroup({
  title,
  children,
}: {
  title: string;
  children: ReactNode[];
}) {
  return (
    <details className="collection-diagnostic-group">
      <summary>
        {title}（{children.length}）
      </summary>
      {children.length ? (
        <div className="collection-diagnostic-grid">{children}</div>
      ) : (
        <p className="muted">暂无记录</p>
      )}
    </details>
  );
}

function instrumentLabel(instrument: string) {
  if (instrument.startsWith("crypto:") || instrument.startsWith("cash:")) {
    return instrument.slice(instrument.indexOf(":") + 1);
  }
  return instrument.startsWith("unknown_instrument:") ? "未知标的" : instrument;
}

function priceScopeLabel(scope: string) {
  return scope === "okx_usdt_fallback" ? "OKX 行情回退" : "共享行情";
}

function exchangeLabel(exchange: string) {
  if (exchange.startsWith("okx:")) return "OKX · " + exchange.slice(4);
  return exchange === "longbridge" ? "长桥" : "币安";
}

export function CollectionDiagnosticsPanel({
  data,
  error,
  controls,
  onOpenChange,
  accountLabel,
  selected,
}: {
  data?: CollectionDiagnostics;
  error?: boolean;
  controls?: ReactNode;
  onOpenChange?: (open: boolean) => void;
  accountLabel: (id: string) => string;
  selected: readonly string[];
}) {
  const showAccount = (id: string) =>
    id === "" || selected.length === 0 || selected.includes(id);
  const backfill = data?.closingBackfill;
  return (
    <details
      className="panel collection-diagnostics"
      onToggle={(event) => onOpenChange?.(event.currentTarget.open)}
    >
      <summary>任务运行诊断</summary>
      {controls}
      {error ? (
        <p role="status">诊断读取失败，正在尝试重新读取。</p>
      ) : !data || !backfill ? (
        <p role="status">正在读取运行诊断…</p>
      ) : (
        <>
          <TaskCard
            title="日终行情回补"
            run={{
              ...backfill,
              lastExecutedAt: backfill.startedAt,
              nextRetryAt: backfill.request.nextRetryAt ?? backfill.nextRetryAt,
              reason: backfill.request.retryReason || backfill.reason,
            }}
          >
            <Metric label="检查时点">
              <Time value={backfill.targetAt} />
            </Metric>
            <Metric label="本轮待补">{backfill.pending} 项</Metric>
            <Metric label="本轮已补">{backfill.filled} 项</Metric>
            {backfill.request.requestPhase && (
              <Metric label="请求进度">
                {states.get(backfill.request.requestPhase)}
              </Metric>
            )}
          </TaskCard>
          <DiagnosticGroup title="钱包采集">
            {data.wallets
              .filter((row) => showAccount(row.accountId))
              .map((row) => (
                <TaskCard
                  key={row.accountId + "/" + row.wallet}
                  title={
                    accountLabel(row.accountId) + " · " + scopeLabel(row.wallet)
                  }
                  run={row}
                >
                  {row.requestPhase && (
                    <Metric label="请求进度">
                      {states.get(row.requestPhase)}
                    </Metric>
                  )}
                  <Metric label="原始批次">{row.batchId}</Metric>
                </TaskCard>
              ))}
          </DiagnosticGroup>
          <DiagnosticGroup title="行情任务">
            {data.prices.map((row) => (
              <TaskCard
                key={row.instrument + "/" + row.scope}
                title={
                  instrumentLabel(row.instrument) +
                  " · " +
                  priceScopeLabel(row.scope)
                }
                run={row}
              >
                <Metric label="采集时点">
                  <Time value={row.targetAt} />
                </Metric>
                {row.requestPhase && (
                  <Metric label="请求进度">
                    {states.get(row.requestPhase)}
                  </Metric>
                )}
              </TaskCard>
            ))}
          </DiagnosticGroup>
          <DiagnosticGroup title="交易所与行情源请求">
            {data.requests
              .filter((row) => showAccount(row.accountId))
              .map((row) => (
                <TaskCard
                  key={[row.exchange, row.route, row.accountId].join("/")}
                  title={exchangeLabel(row.exchange) + " · " + row.route}
                  run={row}
                >
                  <Metric label="适用范围">
                    {row.accountId ? accountLabel(row.accountId) : "公共请求"}
                  </Metric>
                  <Metric label="最近请求失败">
                    {reasonLabel(row.lastFailureReason)}
                  </Metric>
                  {row.retrySkippedReason && (
                    <Metric label="重试未发出">
                      {reasonLabel(row.retrySkippedReason)}
                    </Metric>
                  )}
                </TaskCard>
              ))}
          </DiagnosticGroup>
          <DiagnosticGroup title="日终原始失败记录">
            {data.closingFailures.map((row) => (
              <article
                className="collection-diagnostic-task"
                key={[row.instrument, row.scope, row.origin, row.targetAt].join(
                  "/",
                )}
              >
                <header>
                  <h4>
                    {instrumentLabel(row.instrument) +
                      " · " +
                      priceScopeLabel(row.scope)}
                  </h4>
                  {row.recoveredAt && (
                    <CollectionChip tone="good">行情已补齐</CollectionChip>
                  )}
                </header>
                <dl>
                  <Metric label="检查时点">
                    <Time value={row.targetAt} />
                  </Metric>
                  <Metric label="失败来源">
                    {row.origin === "live" ? "原始采集" : "日终回补"}
                  </Metric>
                  <Metric label="原始失败">{reasonLabel(row.reason)}</Metric>
                  <Metric label="首次失败">
                    <Time value={row.attemptedAt} />
                  </Metric>
                  <Metric label="补齐时间">
                    <Time value={row.recoveredAt} />
                  </Metric>
                </dl>
              </article>
            ))}
          </DiagnosticGroup>
        </>
      )}
    </details>
  );
}
