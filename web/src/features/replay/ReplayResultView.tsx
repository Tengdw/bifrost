import { useId, useState } from "react";
import { displayTime } from "../../shared/displayTime";
import { Badge, Button, Panel } from "../../shared/ui/components";
import "./replay.css";

interface ReplayMetric {
  value: string;
  observedAt?: string;
  tone?: "positive" | "negative";
}

export interface ReplayEventRow {
  key: string;
  at: string;
  event: string;
  isFill: boolean;
  symbol: string;
  orderId: string;
  direction: string;
  side: string;
  quantity: string;
  statusOrPrice: string;
  fee: string;
  delta: string;
  balance: string;
}

interface ReplayResultViewProps {
  title: string;
  recordRange: string;
  coverage?: { label: string; complete: boolean };
  opening: ReplayMetric;
  closing: ReplayMetric;
  explainedChange: ReplayMetric;
  difference: ReplayMetric;
  messages?: string[];
  rows: ReplayEventRow[];
  empty: string;
}

const columns = [
  "时间",
  "事件",
  "交易对",
  "订单号",
  "方向",
  "数量",
  "状态 / 成交价",
  "手续费",
  "持仓变化",
  "按成交推算持仓",
];
const pageSize = 10;

export function ReplayResultView({
  title,
  recordRange,
  coverage,
  opening,
  closing,
  explainedChange,
  difference,
  messages,
  rows,
  empty,
}: ReplayResultViewProps) {
  const summaryId = useId();
  const eventsId = useId();
  const [page, setPage] = useState(1);
  const pages = Math.max(1, Math.ceil(rows.length / pageSize));
  const metrics = [
    { label: "起点", ...opening },
    { label: "终点", ...closing },
    { label: "已解释变化", ...explainedChange },
    { label: "待核对差额", ...difference },
  ];

  return (
    <>
      <Panel padded className="bf-replay-card" aria-labelledby={summaryId}>
        <div className="bf-replay-heading">
          <h2 id={summaryId}>{title}</h2>
          <p className="bf-replay-muted">{recordRange}</p>
          {coverage && (
            <Badge tone={coverage.complete ? "positive" : "neutral"}>
              {coverage.label}
            </Badge>
          )}
        </div>
        <dl className="bf-replay-metrics">
          {metrics.map(({ label, value, observedAt, tone }) => (
            <div key={label}>
              <dt>{label}</dt>
              <dd data-tone={tone}>
                <strong>{value}</strong>
                {observedAt && (
                  <time dateTime={observedAt}>{displayTime(observedAt)}</time>
                )}
              </dd>
            </div>
          ))}
        </dl>
        {messages?.map((message) => (
          <p key={message} className="bf-replay-message bf-replay-muted">
            {message}
          </p>
        ))}
      </Panel>
      <Panel className="bf-replay-card">
        <div className="bf-replay-heading bf-replay-events-heading">
          <div>
            <h2 id={eventsId}>订单与成交</h2>
            <p className="bf-replay-muted">仅成交计入持仓变化，只读记录。</p>
          </div>
          <p className="bf-replay-muted">共 {rows.length} 项</p>
        </div>
        <div
          className="bf-replay-table"
          role="region"
          aria-labelledby={eventsId}
          tabIndex={0}
        >
          <table>
            <thead>
              <tr>
                {columns.map((column) => (
                  <th scope="col" key={column}>
                    {column}
                  </th>
                ))}
              </tr>
            </thead>
            <tbody>
              {rows.length === 0 && (
                <tr>
                  <td colSpan={columns.length} className="bf-replay-empty">
                    {empty}
                  </td>
                </tr>
              )}
              {rows.slice((page - 1) * pageSize, page * pageSize).map((row) => (
                <tr key={row.key}>
                  <td className="bf-replay-mono bf-replay-muted">
                    <time dateTime={row.at}>{displayTime(row.at)}</time>
                  </td>
                  <td>
                    <Badge tone={row.isFill ? "positive" : "neutral"}>
                      {row.event}
                    </Badge>
                  </td>
                  <td>
                    <strong>{row.symbol}</strong>
                  </td>
                  <td className="bf-replay-mono bf-replay-muted">
                    {row.orderId}
                  </td>
                  <td>
                    <Badge
                      tone={
                        row.side === "BUY"
                          ? "positive"
                          : row.side === "SELL"
                            ? "negative"
                            : "neutral"
                      }
                    >
                      {row.direction}
                    </Badge>
                  </td>
                  <td className="bf-replay-mono">{row.quantity}</td>
                  <td>{row.statusOrPrice}</td>
                  <td className="bf-replay-mono">{row.fee}</td>
                  <td className="bf-replay-mono">{row.delta}</td>
                  <td className="bf-replay-mono">{row.balance}</td>
                </tr>
              ))}
            </tbody>
          </table>
        </div>
        {pages > 1 && (
          <nav className="bf-replay-pagination" aria-label="订单与成交分页">
            <Button disabled={page <= 1} onClick={() => setPage(page - 1)}>
              上一页
            </Button>
            <span aria-live="polite">
              第 {page} / {pages} 页
            </span>
            <Button disabled={page >= pages} onClick={() => setPage(page + 1)}>
              下一页
            </Button>
          </nav>
        )}
      </Panel>
    </>
  );
}
