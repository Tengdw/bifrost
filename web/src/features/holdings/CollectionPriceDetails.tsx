import { useState } from "react";
import type { ReactNode } from "react";
import type {
  CollectionPriceDetail,
  CollectionProgressData,
} from "../../api/collectionProgress";
import { displayTime } from "../../shared/displayTime";
import { Panel } from "../../shared/ui/components";
import { reasonLabel } from "./CollectionDiagnostics";
import { CollectionChip } from "./CollectionLayout";
import { collectionStates } from "./CollectionProgress";
import "./collection-price-details.css";

const statusLabels = new Map(collectionStates);
const sessionLabels = {
  regular: "常规盘",
  pre_market: "盘前",
  post_market: "盘后",
  overnight: "夜盘",
};

function abnormal({ status }: CollectionPriceDetail) {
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

function PriceDetail({ row }: { row: CollectionPriceDetail }) {
  const { price, previousSuccess } = row;
  const code = row.instrument.split(":").at(-1)?.replace(/^EQ_/, "");
  const symbol = row.instrument.startsWith("unknown_instrument:")
    ? "未知标的"
    : code;
  const scope = row.scope === "shared" ? "共享行情" : "OKX 回退";
  const reason = row.reason && reasonLabel(row.reason);
  const retryReason = row.retryReason && reasonLabel(row.retryReason);
  return (
    <article aria-label={symbol + " · " + scope}>
      <div className="between collection-price-row-heading">
        <h3 title={row.instrument}>
          {symbol} <span className="muted">{scope}</span>
        </h3>
        <CollectionChip
          tone={
            row.status === "succeeded"
              ? "good"
              : abnormal(row)
                ? "bad"
                : "neutral"
          }
        >
          {statusLabels.get(row.status)}
        </CollectionChip>
      </div>
      <dl>
        <PriceValue label="USD 单价">{price?.priceUsd ?? "—"}</PriceValue>
        <PriceValue label="行情来源">{price?.source ?? "—"}</PriceValue>
        <PriceValue label="行情时段">
          {price?.sourceSession ? sessionLabels[price.sourceSession] : "—"}
        </PriceValue>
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
                {sessionLabels[previousSuccess.sourceSession]}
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
    </article>
  );
}

export function CollectionPriceDetails({
  round,
  error,
}: {
  round?: Pick<CollectionProgressData["prices"], "targetAt" | "details">;
  error?: boolean;
}) {
  const [onlyAbnormal, setOnlyAbnormal] = useState(false);
  const all = round?.details;
  const rows = onlyAbnormal ? all?.filter(abnormal) : all;
  return (
    <Panel padded className="collection-price-details" aria-label="价格明细">
      <header className="between collection-price-heading">
        <div>
          <h2>价格明细</h2>
          <p className="muted">
            整个工作区
            {!error && round?.targetAt && (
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
            onChange={(event) => setOnlyAbnormal(event.target.checked)}
          />
          仅显示异常
        </label>
      </header>
      {error ? (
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
          {rows.map((row) => (
            <PriceDetail key={row.instrument + "/" + row.scope} row={row} />
          ))}
        </div>
      )}
    </Panel>
  );
}
