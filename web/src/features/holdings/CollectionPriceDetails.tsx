import { useEffect, useId, useState } from "react";
import type { ReactNode } from "react";
import {
  readCollectionPriceHistory,
  type CollectionPriceDetail,
  type CollectionPriceHistory,
  type CollectionProgressData,
} from "../../api/collectionProgress";
import { RequestError } from "../../api/snapshots";
import {
  equityFallbackLabels,
  equitySessionLabels,
} from "../../shared/assetLabels";
import { displayTime } from "../../shared/displayTime";
import { Panel } from "../../shared/ui/components";
import { reasonLabel } from "./CollectionDiagnostics";
import { CollectionChip } from "./CollectionLayout";
import { collectionStates } from "./CollectionProgress";
import "./collection-price-details.css";

const historyLabel = "最近 24 小时采集记录";
type PriceEvidence = CollectionPriceHistory["rows"][number];
type LoadHistory = typeof readCollectionPriceHistory;

const statusLabels = new Map(collectionStates);

function abnormal({ status }: Pick<PriceEvidence, "status">) {
  return (
    status === "failed" || status === "interrupted" || status === "waitingRetry"
  );
}

function PriceTime({ at }: { at: string | null }) {
  return at ? <time dateTime={at}>{displayTime(at)}</time> : "—";
}

function PriceValue({
  label,
  children,
}: {
  label: string;
  children: ReactNode;
}) {
  return (
    <div>
      <dt>{label}</dt>
      <dd>{children}</dd>
    </div>
  );
}

function PriceStatus({ status }: Pick<PriceEvidence, "status">) {
  return (
    <CollectionChip
      tone={
        status === "succeeded"
          ? "good"
          : abnormal({ status })
            ? "bad"
            : "neutral"
      }
    >
      {statusLabels.get(status)}
    </CollectionChip>
  );
}

function PriceEvidenceFields({
  row,
}: {
  row: Omit<PriceEvidence, "targetAt">;
}) {
  const { price } = row;
  const reason = row.reason && reasonLabel(row.reason);
  const retryReason = row.retryReason && reasonLabel(row.retryReason);
  return (
    <>
      <dl>
        <PriceValue label="USD 单价">{price?.priceUsd ?? "—"}</PriceValue>
        <PriceValue label="行情来源">{price?.source ?? "—"}</PriceValue>
        <PriceValue label="行情时段">
          {price?.sourceSession
            ? equitySessionLabels[price.sourceSession]
            : "—"}
        </PriceValue>
        {price?.equityFallback && (
          <PriceValue label="取价依据">
            {equityFallbackLabels[price.equityFallback]}
          </PriceValue>
        )}
        <PriceValue label="行情时间">
          <PriceTime at={price?.marketAt ?? null} />
        </PriceValue>
        <PriceValue label="实际采集时间">
          <PriceTime at={row.collectedAt} />
        </PriceValue>
      </dl>
      {(reason ||
        retryReason ||
        row.retryCount !== null ||
        row.nextRetryAt) && (
        <div className="collection-price-evidence muted">
          {reason && <span>{reason}</span>}
          {retryReason && retryReason !== reason && (
            <span>重试原因 {retryReason}</span>
          )}
          {row.retryCount !== null && <span>已重试 {row.retryCount} 次</span>}
          {row.nextRetryAt && (
            <span>
              下次重试 <PriceTime at={row.nextRetryAt} />
            </span>
          )}
        </div>
      )}
    </>
  );
}

function PriceHistoryRecords({
  id,
  instrument,
  scope,
  loadHistory,
  onUnauthorized,
}: {
  id: string;
  instrument: string;
  scope: PriceEvidence["scope"];
  loadHistory: LoadHistory;
  onUnauthorized?: () => void;
}) {
  const [history, setHistory] = useState<CollectionPriceHistory | "error">();
  useEffect(() => {
    const controller = new AbortController();
    const { signal } = controller;
    setHistory(undefined);
    void loadHistory(instrument, scope, signal).then(
      (result) => {
        if (!signal.aborted) setHistory(result);
      },
      (reason: unknown) => {
        if (signal.aborted) return;
        setHistory("error");
        if (reason instanceof RequestError && reason.status === 401)
          onUnauthorized?.();
      },
    );
    return () => controller.abort();
  }, [instrument, scope, loadHistory, onUnauthorized]);

  return (
    <section
      id={id}
      aria-label={historyLabel}
      className="collection-price-history"
    >
      {history === "error" ? (
        <p role="alert">采集记录读取失败</p>
      ) : !history ? (
        <p className="muted" role="status">
          正在读取采集记录…
        </p>
      ) : (
        <>
          <p className="muted">
            截至北京时间 <PriceTime at={history.asOf} />
          </p>
          {history.rows.length ? (
            <ol>
              {history.rows.map((row) => (
                <li key={row.targetAt}>
                  <div className="between collection-price-row-heading">
                    <strong>
                      采集目标 <PriceTime at={row.targetAt} />
                    </strong>
                    <PriceStatus status={row.status} />
                  </div>
                  <PriceEvidenceFields row={row} />
                </li>
              ))}
            </ol>
          ) : (
            <p className="muted" role="status">
              最近 24 小时暂无采集记录
            </p>
          )}
        </>
      )}
    </section>
  );
}

function PriceDetail({
  row,
  expanded,
  onToggle,
  targetAt,
  revision,
  loadHistory,
  onUnauthorized,
}: {
  row: CollectionPriceDetail;
  expanded: boolean;
  onToggle: () => void;
  targetAt?: string | null;
  revision: number;
  loadHistory: LoadHistory;
  onUnauthorized?: () => void;
}) {
  const historyId = useId();
  const { previousSuccess } = row;
  const code = row.instrument.split(":").at(-1)?.replace(/^EQ_/, "");
  const symbol = row.instrument.startsWith("unknown_instrument:")
    ? "未知标的"
    : code;
  const scope = row.scope === "shared" ? "共享行情" : "OKX 回退";
  return (
    <article aria-label={symbol + " · " + scope}>
      <div className="between collection-price-row-heading">
        <h3 title={row.instrument}>
          {symbol} <span className="muted">{scope}</span>
        </h3>
        <PriceStatus status={row.status} />
      </div>
      <PriceEvidenceFields row={row} />
      {previousSuccess && (
        <div className="collection-price-previous">
          <strong>最近成功（参考）</strong>
          <dl>
            <PriceValue label="USD 单价">{previousSuccess.priceUsd}</PriceValue>
            {previousSuccess.source && (
              <PriceValue label="行情来源">{previousSuccess.source}</PriceValue>
            )}
            {previousSuccess.sourceSession && (
              <PriceValue label="行情时段">
                {equitySessionLabels[previousSuccess.sourceSession]}
              </PriceValue>
            )}
            {previousSuccess.equityFallback && (
              <PriceValue label="取价依据">
                {equityFallbackLabels[previousSuccess.equityFallback]}
              </PriceValue>
            )}
            <PriceValue label="行情时间">
              <PriceTime at={previousSuccess.marketAt} />
            </PriceValue>
            <PriceValue label="实际采集时间">
              <PriceTime at={previousSuccess.collectedAt} />
            </PriceValue>
          </dl>
        </div>
      )}
      <button
        type="button"
        className="collection-price-history-toggle"
        aria-expanded={expanded}
        aria-controls={expanded ? historyId : undefined}
        onClick={onToggle}
      >
        {historyLabel}
      </button>
      {expanded && (
        <PriceHistoryRecords
          key={JSON.stringify([
            targetAt,
            revision,
            row.status,
            row.collectedAt,
            row.reason,
            row.retryReason,
            row.retryCount,
            row.nextRetryAt,
            row.price,
          ])}
          id={historyId}
          instrument={row.instrument}
          scope={row.scope}
          loadHistory={loadHistory}
          onUnauthorized={onUnauthorized}
        />
      )}
    </article>
  );
}

export function CollectionPriceDetails({
  round,
  error,
  unavailable,
  revision = 0,
  loadHistory = readCollectionPriceHistory,
  onUnauthorized,
}: {
  round?: Pick<CollectionProgressData["prices"], "targetAt" | "details">;
  error?: boolean;
  unavailable?: boolean;
  revision?: number;
  loadHistory?: LoadHistory;
  onUnauthorized?: () => void;
}) {
  const [onlyAbnormal, setOnlyAbnormal] = useState(false);
  const [expanded, setExpanded] = useState<string>();
  const all = round?.details;
  const rows = onlyAbnormal ? all?.filter(abnormal) : all;
  return (
    <Panel padded className="collection-price-details" aria-label="价格明细">
      <header className="between collection-price-heading">
        <div>
          <h2>价格明细</h2>
          <p className="muted">
            整个工作区
            {!unavailable && !error && round?.targetAt && (
              <>
                {" "}
                · 北京时间 <PriceTime at={round.targetAt} />
              </>
            )}
          </p>
        </div>
        <label>
          <input
            type="checkbox"
            checked={onlyAbnormal}
            onChange={(event) => {
              setOnlyAbnormal(event.target.checked);
              setExpanded(undefined);
            }}
          />
          仅显示异常
        </label>
      </header>
      {unavailable ? (
        <p className="muted" role="status">
          所选账号不可用
        </p>
      ) : error ? (
        <p role="alert">价格明细读取失败</p>
      ) : !rows?.length ? (
        <p className="muted" role="status">
          {!all
            ? "正在读取价格明细…"
            : all.length
              ? "本轮暂无异常价格任务"
              : "暂无价格采集任务"}
        </p>
      ) : (
        <div className="collection-price-list">
          {rows.map((row) => {
            const key = row.instrument + "/" + row.scope;
            return (
              <PriceDetail
                key={key}
                row={row}
                expanded={expanded === key}
                onToggle={() =>
                  setExpanded((current) => (current === key ? undefined : key))
                }
                targetAt={round?.targetAt}
                revision={revision}
                loadHistory={loadHistory}
                onUnauthorized={onUnauthorized}
              />
            );
          })}
        </div>
      )}
    </Panel>
  );
}
