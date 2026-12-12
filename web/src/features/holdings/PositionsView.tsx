import { useId, useRef } from "react";
import { Button, Panel } from "../../shared/ui/components";
import {
  MASKED_AMOUNT,
  maskDiagnostic,
  useAmountsHidden,
} from "../../shared/amountPrivacy";
import { CollectionChip, CollectionTable } from "./CollectionLayout";
import "./positions.css";

const directions = [
  { value: "all", label: "全部方向" },
  { value: "long", label: "仅看多仓" },
  { value: "short", label: "仅看空仓" },
  { value: "net", label: "仅看净仓" },
] as const;

const sides = new Map<
  string,
  { label: string; tone: "good" | "bad" | "neutral" }
>([
  ["long", { label: "多仓", tone: "good" }],
  ["short", { label: "空仓", tone: "bad" }],
  ["net", { label: "净仓", tone: "neutral" }],
]);

export type PositionDirection = (typeof directions)[number]["value"];

export interface PositionDisplayRow {
  id: string;
  account: string;
  symbol: string;
  side: string;
  mode?: string;
  marginMode?: string;
  quantity: string;
  marginAsset: string;
  unrealized: string | null;
  pnlSign: number;
  notional: string | null;
}

export type PositionsViewState =
  | { kind: "loading" }
  | { kind: "error"; message: string; retry?: () => void }
  | {
      kind: "ready";
      rows: PositionDisplayRow[];
      empty: string;
      notices: { id: string; text: string }[];
    };

export function PositionsView({
  state,
  direction,
  onDirection,
}: {
  state: PositionsViewState;
  direction: PositionDirection;
  onDirection: (direction: PositionDirection) => void;
}) {
  const heading = useId();
  const headingRef = useRef<HTMLHeadingElement>(null);
  const hidden = useAmountsHidden();
  const allRows = state.kind === "ready" ? state.rows : [];
  const rows = allRows.filter(
    (row) => direction === "all" || row.side === direction,
  );
  const showNet =
    direction === "net" || allRows.some((row) => row.side === "net");

  function amount(value: string | null) {
    if (value === null) return "—";
    return hidden ? MASKED_AMOUNT : value;
  }

  return (
    <Panel
      className="collection-table-panel positions-view"
      aria-labelledby={heading}
    >
      <div className="between positions-heading">
        <div className="row">
          <h2 id={heading} ref={headingRef} tabIndex={-1}>
            合约仓位
          </h2>
          <p className="muted">仓位名义价值单列，不计入组合权益。</p>
        </div>
        <div className="row">
          <select
            aria-label="仓位方向"
            value={direction}
            disabled={state.kind !== "ready"}
            onChange={(event) => {
              const option = directions.find(
                ({ value }) => value === event.target.value,
              );
              if (option) onDirection(option.value);
            }}
          >
            {directions
              .filter(({ value }) => value !== "net" || showNet)
              .map(({ value, label }) => (
                <option key={value} value={value}>
                  {label}
                </option>
              ))}
          </select>
          {state.kind === "ready" && (
            <span className="muted" role="status">
              共 {rows.length} 项
            </span>
          )}
        </div>
      </div>
      {state.kind === "error" && (
        <div className="positions-status">
          <p role="alert">{state.message}</p>
          {state.retry && (
            <Button
              onClick={() => {
                headingRef.current?.focus({ preventScroll: true });
                state.retry?.();
              }}
            >
              重试读取仓位
            </Button>
          )}
        </div>
      )}
      {state.kind === "loading" && (
        <p className="positions-status muted" role="status">
          正在读取合约仓位…
        </p>
      )}
      {state.kind === "ready" && (
        <>
          {state.notices.length > 0 && (
            <div className="collection-table-note positions-notices">
              {state.notices.map(({ id, text }) => (
                <p key={id} role="alert">
                  {hidden ? maskDiagnostic(text) : text}
                </p>
              ))}
            </div>
          )}
          {rows.length === 0 ? (
            <p className="positions-status muted" role="status">
              {allRows.length ? "所选方向暂无合约仓位" : state.empty}
            </p>
          ) : (
            <CollectionTable
              title="仓位列表"
              columns={[
                "账号",
                "合约",
                "方向",
                "账户模式",
                "保证金模式",
                "数量",
                "保证金币",
                "未实现盈亏",
                "名义价值",
              ]}
              numeric={[5, 7, 8]}
              empty={state.empty}
            >
              {rows.map((row) => {
                const side = sides.get(row.side);
                const pnlTone =
                  hidden || row.pnlSign === 0
                    ? ""
                    : row.pnlSign > 0
                      ? " positions-pnl-positive"
                      : " positions-pnl-negative";
                return (
                  <tr key={row.id}>
                    <td>{row.account}</td>
                    <td>
                      <strong>{row.symbol}</strong>
                    </td>
                    <td>
                      <CollectionChip tone={side?.tone}>
                        {side?.label ?? (row.side || "—")}
                      </CollectionChip>
                    </td>
                    <td className="muted">{row.mode || "—"}</td>
                    <td className="muted">{row.marginMode || "—"}</td>
                    <td className="collection-number collection-mono">
                      {amount(row.quantity)}
                    </td>
                    <td className="muted">{row.marginAsset || "—"}</td>
                    <td
                      className={"collection-number collection-mono" + pnlTone}
                    >
                      <strong>{amount(row.unrealized)}</strong>
                    </td>
                    <td className="collection-number collection-mono">
                      {amount(row.notional)}
                    </td>
                  </tr>
                );
              })}
            </CollectionTable>
          )}
        </>
      )}
    </Panel>
  );
}
