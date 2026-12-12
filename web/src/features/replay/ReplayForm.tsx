import { useId, useState } from "react";
import type { FormEvent, Ref } from "react";
import type { Direction, Market } from "../../api/replay";
import { Button, Panel } from "../../shared/ui/components";
import { validateReplayDates } from "./replayDates";
import "./replay.css";

export interface ReplayDraft {
  wallet: Market;
  asset: string;
  positionSide: Direction;
  from: string;
  to: string;
}

export const directionLabels: Record<Direction, string> = {
  BOTH: "净仓",
  LONG: "多仓",
  SHORT: "空仓",
};

function validateReplayDraft(draft: ReplayDraft, today: string) {
  if (!draft.asset) return "请输入资产或合约交易对。";
  if (!/^[\p{L}\p{N}_.-]{1,50}$/u.test(draft.asset))
    return "请输入有效的资产或合约交易对。";
  return validateReplayDates(draft.from, draft.to, today);
}

export function ReplayForm({
  title,
  today,
  draft,
  assets = [],
  catalogFailed = false,
  querying = false,
  heading,
  onChange,
  onQuery,
  onClose,
}: {
  title: string;
  today: string;
  draft: ReplayDraft;
  assets?: string[];
  catalogFailed?: boolean;
  querying?: boolean;
  heading?: Ref<HTMLHeadingElement>;
  onChange: (draft: ReplayDraft) => void;
  onQuery: (draft: ReplayDraft) => void;
  onClose?: () => void;
}) {
  const titleId = useId();
  const assetsId = useId();
  const walletLabel = useId();
  const directionLabel = useId();
  const errorId = useId();
  const [error, setError] = useState("");
  const spot = draft.wallet === "spot";

  function update(changes: Partial<ReplayDraft>) {
    setError("");
    onChange({ ...draft, ...changes });
  }

  function submit(event: FormEvent<HTMLFormElement>) {
    event.preventDefault();
    if (querying) return;
    const next = { ...draft, asset: draft.asset.trim().toUpperCase() };
    const validation = validateReplayDraft(next, today);
    setError(validation);
    if (!validation) onQuery(next);
  }

  return (
    <Panel padded className="bf-replay-card" aria-labelledby={titleId}>
      <div className="bf-replay-heading">
        <h2 id={titleId} tabIndex={heading ? -1 : undefined} ref={heading}>
          {title}
        </h2>
        <p className="bf-replay-muted">北京时间最多连续 90 天</p>
        {onClose && <Button onClick={onClose}>关闭持仓变动</Button>}
      </div>
      <form
        className="bf-replay-form"
        aria-describedby={error ? errorId : undefined}
        onSubmit={submit}
        noValidate
      >
        <label>
          <span id={walletLabel}>钱包</span>
          <select
            aria-labelledby={walletLabel}
            value={draft.wallet}
            onChange={(event) =>
              update({
                wallet: event.target.value === "usdm" ? "usdm" : "spot",
                asset: "",
                positionSide: "BOTH",
              })
            }
          >
            <option value="spot">现货</option>
            <option value="usdm">U 本位合约</option>
          </select>
        </label>
        <label className="bf-replay-asset">
          <span>{spot ? "资产" : "合约交易对"}</span>
          <input
            list={assets.length > 0 ? assetsId : undefined}
            placeholder={spot ? "例如 BTC" : "例如 BTCUSDT"}
            autoComplete="off"
            value={draft.asset}
            onChange={(event) => update({ asset: event.target.value })}
          />
          {assets.length > 0 && (
            <datalist id={assetsId}>
              {assets.map((asset) => (
                <option key={asset} value={asset} />
              ))}
            </datalist>
          )}
        </label>
        {!spot && (
          <label>
            <span id={directionLabel}>仓位方向</span>
            <select
              aria-labelledby={directionLabel}
              value={draft.positionSide}
              onChange={(event) => {
                const value = event.target.value;
                update({
                  positionSide:
                    value === "LONG" || value === "SHORT" ? value : "BOTH",
                });
              }}
            >
              {(Object.keys(directionLabels) as Direction[]).map(
                (direction) => (
                  <option key={direction} value={direction}>
                    {directionLabels[direction]}
                  </option>
                ),
              )}
            </select>
          </label>
        )}
        <label className="bf-replay-date">
          <span>开始日期</span>
          <input
            type="date"
            required
            max={draft.to || today}
            value={draft.from}
            onChange={(event) => update({ from: event.target.value })}
          />
        </label>
        <label className="bf-replay-date">
          <span>结束日期</span>
          <input
            type="date"
            required
            min={draft.from}
            max={today}
            value={draft.to}
            onChange={(event) => update({ to: event.target.value })}
          />
        </label>
        <Button
          className="bf-replay-submit"
          type="submit"
          variant="primary"
          aria-disabled={querying}
          aria-busy={querying}
        >
          查询持仓变动
        </Button>
      </form>
      {querying && (
        <p className="bf-replay-message bf-replay-muted" role="status">
          正在读取持仓变动…
        </p>
      )}
      {catalogFailed && (
        <p className="bf-replay-message bf-replay-muted" role="status">
          资产目录读取失败，可直接输入资产查询。
        </p>
      )}
      {error && (
        <p
          id={errorId}
          className="bf-replay-message bf-replay-error"
          role="alert"
        >
          {error}
        </p>
      )}
    </Panel>
  );
}
