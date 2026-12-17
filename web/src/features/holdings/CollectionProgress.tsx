import type {
  CollectionCounts,
  CollectionProgressData,
} from "../../api/collectionProgress";
import { displayTime } from "../../shared/displayTime";

export const collectionStates = [
  ["succeeded", "成功"],
  ["failed", "失败"],
  ["running", "进行中"],
  ["waitingRetry", "等待重试"],
  ["queued", "等待启动"],
  ["interrupted", "中断"],
  ["other", "其他"],
] as const;

type Round = CollectionCounts & { targetAt: string | null };

function Counts({ counts }: { counts: CollectionCounts }) {
  return (
    <span className="collection-round-counts">
      <span>共 {counts.total} 项</span>
      {collectionStates.map(([state, label]) =>
        counts[state] > 0 ? (
          <span key={state}>
            {label} {counts[state]}
          </span>
        ) : null,
      )}
    </span>
  );
}

function RoundProgress({
  title,
  round,
  error,
  unavailable,
  children,
}: {
  title: string;
  round?: Round;
  error: boolean;
  unavailable?: boolean;
  children?: React.ReactNode;
}) {
  return (
    <div className="collection-round" role="group" aria-label={title}>
      <div className="collection-round-heading">
        <strong>{title}</strong>
        {!unavailable && !error && round?.targetAt && (
          <time className="muted" dateTime={round.targetAt}>
            北京时间 {displayTime(round.targetAt)}
          </time>
        )}
      </div>
      {unavailable ? (
        <span className="muted">所选账号不可用</span>
      ) : error ? (
        <span className="negative">读取失败</span>
      ) : !round ? (
        <span className="muted">读取中…</span>
      ) : round.total === 0 ? (
        <span className="muted">暂无采集任务</span>
      ) : (
        <>
          <Counts counts={round} />
          {children}
        </>
      )}
    </div>
  );
}

export function CollectionProgress({
  quantity,
  prices,
  error = false,
  quantityError = error,
  quantityUnavailable,
  pricesUnavailable,
}: Partial<CollectionProgressData> & {
  error?: boolean;
  quantityError?: boolean;
  quantityUnavailable?: boolean;
  pricesUnavailable?: boolean;
}) {
  return (
    <section className="collection-rounds" aria-label="数量与价格进度">
      <RoundProgress
        title="数量 · 所选账号"
        round={quantity}
        error={quantityError}
        unavailable={quantityUnavailable}
      />
      <RoundProgress
        title="价格 · 整个工作区"
        round={prices}
        error={error}
        unavailable={pricesUnavailable}
      >
        {prices && (
          <div className="muted collection-price-scopes">
            <span>共享 {prices.shared.total} 项</span>
            <span>OKX 回退 {prices.okxFallback.total} 项</span>
          </div>
        )}
      </RoundProgress>
    </section>
  );
}
