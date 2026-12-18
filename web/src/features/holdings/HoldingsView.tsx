import { compareUsdDescending } from "../../shared/decimal";
import { displayTime } from "../../shared/displayTime";
import { useId, useState } from "react";
import type { ReactNode } from "react";
import { distributionColors } from "../../shared/ui/chartColors";
import { Button, Panel } from "../../shared/ui/components";
import { CollectionChip, CollectionTable } from "./CollectionLayout";

export function HoldingsSummary({
  total,
  subtotal,
  complete,
  reason,
  status,
  statusSummary,
  notice,
}: {
  total: string;
  subtotal: string;
  complete: boolean;
  reason?: ReactNode;
  status: ReactNode;
  statusSummary: string;
  notice?: ReactNode;
}) {
  return (
    <Panel padded className="collection-valuation" aria-label="本批资产">
      <div className="between">
        <h2>本批资产估值摘要</h2>
        <CollectionChip tone={complete ? "good" : "bad"}>
          {complete ? "估值完整" : "估值待核对"}
        </CollectionChip>
      </div>
      <dl className="collection-valuation-totals">
        <div>
          <dt className="muted">组合总额（USD）</dt>
          <dd className="collection-total-line">
            <strong className="collection-total">{total}</strong>
          </dd>
          {reason && <p className="muted">{reason}</p>}
        </div>
        <div>
          <dt className="muted">已估值小计（USD）</dt>
          <dd className="collection-total-line">
            <strong className="collection-total">{subtotal}</strong>
          </dd>
          <p className="muted">仅统计已获取有效价格的持仓</p>
        </div>
      </dl>
      <section aria-label="采集状态与估值完整性">
        {notice}
        <details className="collection-valuation-details" open={!complete}>
          <summary>
            <span className="muted">{statusSummary}</span>
            <span className="collection-accent">
              <span className="collection-show-details">展开明细</span>
              <span className="collection-collapse">收起明细</span>
            </span>
          </summary>
          <div className="collection-status-list">{status}</div>
        </details>
      </section>
    </Panel>
  );
}

export type DistributionMode = "wallet" | "category";

export interface CollectionGroup {
  key: string;
  label: string;
  total: string | null;
  subtotal: string;
  zero: boolean;
  share: string | null;
  valueUsd: string | null;
  shareText: string;
  note?: string;
}

export function HoldingsDistribution({
  mode,
  onMode,
  groups: unsortedGroups,
  chartAmount,
  chartNote,
  labels = { wallet: "按钱包", category: "按资产类别" },
}: {
  mode: DistributionMode;
  onMode: (mode: DistributionMode) => void;
  groups: CollectionGroup[];
  chartAmount: string;
  chartNote: string;
  labels?: Record<DistributionMode, string>;
}) {
  const groups = [...unsortedGroups].sort((a, b) =>
    compareUsdDescending(a.valueUsd, b.valueUsd),
  );
  const colors = distributionColors(
    groups.map((group) => group.key),
    mode,
  );
  const shares = groups.map(({ share }) => Number(share ?? "0"));
  const chartShares = shares.every((share) => share >= 0) ? shares : [];
  let angle = 0;
  const stops = chartShares.flatMap((share, index) => {
    if (share <= 0) return [];
    const start = Math.min(angle, 360);
    angle += 360 * share;
    return [`${colors[index]} ${start}deg ${Math.min(angle, 360)}deg`];
  });

  return (
    <div className="collection-holdings-grid">
      <Panel padded aria-label="资产分布">
        <div className="between">
          <h2>资产分布</h2>
          <div
            className="collection-switch"
            role="group"
            aria-label="资产分布维度"
          >
            <Button
              aria-pressed={mode === "wallet"}
              onClick={() => onMode("wallet")}
            >
              {labels.wallet}
            </Button>
            <Button
              aria-pressed={mode === "category"}
              onClick={() => onMode("category")}
            >
              {labels.category}
            </Button>
          </div>
        </div>
        <p className="muted collection-chart-note">{chartNote}</p>
        <div className="collection-chart">
          <div
            className="collection-ring"
            style={{
              background: stops.length
                ? `conic-gradient(${stops.join(", ")}, var(--bf-border) ${Math.min(angle, 360)}deg 360deg)`
                : "var(--bf-border)",
            }}
          >
            <div>
              <span className="muted">已估值</span>
              <strong>{chartAmount}</strong>
            </div>
          </div>
          <ul className="collection-legend" aria-label="分组占比">
            {groups.map((group, index) => (
              <li key={group.key}>
                <span className="collection-legend-label">
                  <span
                    aria-hidden="true"
                    style={{
                      background:
                        chartShares[index] > 0
                          ? colors[index]
                          : "var(--bf-border)",
                    }}
                  />
                  {group.label}
                </span>
                <span>{group.shareText}</span>
              </li>
            ))}
          </ul>
        </div>
      </Panel>
      <Panel
        padded
        aria-label={mode === "wallet" ? "按钱包明细" : "按类别明细"}
      >
        <div className="between">
          <h2>{mode === "wallet" ? "按钱包明细" : "按类别明细"}</h2>
          <span className="muted">单位：USD</span>
        </div>
        <ul className="collection-group-details">
          {groups.map((group) => (
            <li className="collection-group-row" key={group.key}>
              <div className="between">
                <strong>{group.label}</strong>
                {group.total === null ? (
                  <div className="row collection-group-metrics">
                    <div>
                      <span className="muted">完整金额</span>
                      <strong>—</strong>
                    </div>
                    <div>
                      <span className="muted">已估值小计</span>
                      <strong>{group.subtotal}</strong>
                    </div>
                  </div>
                ) : group.zero ? (
                  <CollectionChip tone="good">
                    已确认 {group.total}
                  </CollectionChip>
                ) : (
                  <strong>{group.total}</strong>
                )}
              </div>
              {group.note && (
                <p className="muted collection-group-note">{group.note}</p>
              )}
            </li>
          ))}
        </ul>
      </Panel>
    </div>
  );
}

interface HoldingRow {
  key: string;
  symbol: string;
  account: ReactNode;
  wallet: string;
  quantity: string;
  value: string;
  quantityState: string;
  priceState: string;
  evidence?: ReactNode;
}

export function snapshotStateLabel(state: string) {
  switch (state) {
    case "succeeded":
      return "已采集";
    case "failed":
      return "失败";
    case "running":
      return "进行中";
    case "partial":
      return "待核对";
    case "interrupted":
      return "中断";
    case "not_collected":
      return "未采集";
    case "not_required":
      return "无需报价";
    default:
      return "—";
  }
}

function HoldingSnapshotChip({ state }: { state: string }) {
  const tone =
    state === "succeeded"
      ? "good"
      : state === "failed" || state === "interrupted"
        ? "bad"
        : state === "partial" || state === "running"
          ? "info"
          : "neutral";
  return (
    <CollectionChip tone={tone}>{snapshotStateLabel(state)}</CollectionChip>
  );
}

export function HoldingsTable({
  rows,
  empty,
  filters,
  sorted,
  notices,
  targetAt,
}: {
  rows: HoldingRow[];
  empty: string;
  filters?: ReactNode;
  sorted?: boolean;
  notices?: ReactNode;
  targetAt?: string | null;
}) {
  return (
    <Panel className="collection-table-panel">
      <div className="collection-padded between collection-table-heading">
        <div>
          <h2>同批持仓明细</h2>
          {targetAt && (
            <p className="muted">
              目标时点 <time dateTime={targetAt}>{displayTime(targetAt)}</time>
            </p>
          )}
        </div>
        <div className="row">
          {filters}
          <span className="muted">共 {rows.length} 项</span>
        </div>
      </div>
      {notices && (
        <div className="collection-table-note collection-padded">{notices}</div>
      )}
      <CollectionTable
        title="同批持仓明细"
        columns={[
          "标的",
          "所属钱包",
          "数量",
          "估值（USD）",
          "数量快照",
          "价格快照",
        ]}
        numeric={[2, 3]}
        sorted={sorted ? { column: 3, order: "descending" } : undefined}
        empty={empty}
      >
        {rows.map((row) => (
          <HoldingTableRow key={row.key} row={row} />
        ))}
      </CollectionTable>
    </Panel>
  );
}

function HoldingTableRow({ row }: { row: HoldingRow }) {
  const [expanded, setExpanded] = useState(false);
  const evidenceId = useId();
  return (
    <>
      <tr>
        <td>
          <strong>{row.symbol}</strong>
          {row.evidence && (
            <Button
              variant="link"
              className="collection-expand"
              aria-label={`${expanded ? "收起" : "展开"} ${row.symbol} 持仓`}
              aria-expanded={expanded}
              aria-controls={expanded ? evidenceId : undefined}
              onClick={() => setExpanded(!expanded)}
            >
              {expanded ? "收起" : "展开"}
            </Button>
          )}
        </td>
        <td>
          <CollectionChip>
            {row.account} {row.wallet}
          </CollectionChip>
        </td>
        <td>{row.quantity}</td>
        <td>
          <strong>{row.value}</strong>
        </td>
        <td>
          <HoldingSnapshotChip state={row.quantityState} />
        </td>
        <td>
          <HoldingSnapshotChip state={row.priceState} />
        </td>
      </tr>
      {expanded && (
        <tr className="collection-evidence-row">
          <td colSpan={6} id={evidenceId}>
            {row.evidence}
          </td>
        </tr>
      )}
    </>
  );
}
