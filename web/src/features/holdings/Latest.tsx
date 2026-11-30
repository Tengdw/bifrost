import { displayTime } from "../../shared/displayTime";
import { Positions } from "./Positions";
import { useEffect, useState } from "react";
import { Alert, Button, Segmented, Table } from "antd";
import { latest, RequestError } from "../../api/snapshots";
import type { Account, Group } from "../../api/snapshots";
import { useAmountFormatters } from "../../shared/AmountFormattersContext";

const names: Record<string, string> = {
  spot: "现货钱包",
  funding: "资金钱包",
  earn: "赚币钱包",
  usdm: "U 本位合约",
  us_equity: "美股",
  other: "其他资产",
};
const balanceComponents = new Set([
  "free",
  "locked",
  "freeze",
  "withdrawing",
  "collateralAmount",
  "redeemingAmt",
]);
function displayEquitySymbols(text: string) {
  return text
    .replace(/\bEQ_SKHYV\b/g, "SKHY")
    .replace(/\bEQ_(?=[A-Z0-9])/g, "");
}
function compareUsdDescending(left: string | null, right: string | null) {
  if (left === right) return 0;
  if (left === null) return 1;
  if (right === null) return -1;

  // 对齐小数位后再比较，保留 API 金额的完整精度。
  const [leftWhole, leftFraction = ""] = left.split(".");
  const [rightWhole, rightFraction = ""] = right.split(".");
  const scale = Math.max(leftFraction.length, rightFraction.length);
  const leftScaled = BigInt(leftWhole + leftFraction.padEnd(scale, "0"));
  const rightScaled = BigInt(rightWhole + rightFraction.padEnd(scale, "0"));
  if (leftScaled > rightScaled) return -1;
  return leftScaled < rightScaled ? 1 : 0;
}
function percentage(ratio: string | null) {
  if (ratio === null) return "—";
  const [whole, digits = ""] = ratio.split(".");
  const fraction = digits.padEnd(2, "0");
  const rest = fraction.slice(2).replace(/0+$/, "");
  return (
    (whole + fraction.slice(0, 2)).replace(/^0+(?=\d)/, "") +
    (rest ? "." + rest : "") +
    "%"
  );
}
type State =
  | { kind: "loading" | "running" | "login" | "error" | "empty" }
  | { kind: "ready"; data: Awaited<ReturnType<typeof latest>> };
export function Latest({
  accountIds = [],
  revision = 0,
  managed = false,
  accountNames = [],
}: {
  accountIds?: string[];
  revision?: number;
  managed?: boolean;
  accountNames?: Account[];
}) {
  const { assetAmount, marketQuantity, marketQuoteAmount } =
    useAmountFormatters();
  const usdAmount = (value: string | null | undefined) =>
    assetAmount(value, "USD");
  const [state, setState] = useState<State>({ kind: "loading" });
  const [attempt, retry] = useState(0);
  const [mode, setMode] = useState("按钱包");
  useEffect(() => {
    const controller = new AbortController();
    let timer: ReturnType<typeof setTimeout>;
    setState({ kind: "loading" });
    latest(controller.signal, accountIds)
      .then((data) => {
        if (!controller.signal.aborted) setState({ kind: "ready", data });
      })
      .catch((e: unknown) => {
        if (
          !controller.signal.aborted &&
          e instanceof RequestError &&
          e.code === "batch_running"
        ) {
          setState({ kind: "running" });
          timer = setTimeout(() => retry((n) => n + 1), 1000);
          return;
        }
        if (!controller.signal.aborted)
          setState({
            kind:
              e instanceof RequestError && e.status === 401
                ? "login"
                : e instanceof RequestError && e.missingSnapshot
                  ? "empty"
                  : "error",
          });
      });
    return () => {
      controller.abort();
      clearTimeout(timer);
    };
  }, [attempt, accountIds.join(","), revision]);
  if (state.kind !== "ready")
    return (
      <section className="bf-panel bf-empty-state" aria-live="polite">
        <p>
          {state.kind === "running"
            ? "正在采集，结束后自动读取…"
            : state.kind === "loading"
              ? "正在读取同批持仓…"
              : state.kind === "empty"
                ? "暂无已采集批次"
                : state.kind === "login"
                  ? "会话已过期，请重新登录。"
                  : "读取失败，请重试。"}
        </p>
        {state.kind !== "loading" && state.kind !== "running" && (
          <Button
            onClick={() =>
              state.kind === "login"
                ? window.location.reload()
                : retry(attempt + 1)
            }
          >
            {state.kind === "login" ? "重新登录" : "重新读取"}
          </Button>
        )}
      </section>
    );
  const { overview: o, items } = state.data;
  const wallets = mode === "按钱包";
  const groups = wallets
    ? o.allocation.map((g) => ({ ...g, key: g.wallet }))
    : o.assetClassAllocation.map((g) => ({ ...g, key: g.assetClass }));
  const aliases = new Map(accountNames.map(({ id, alias }) => [id, alias]));
  const accountLabel = (id: string) => (
    <span title={id}>{aliases.get(id) ?? id}</span>
  );
  return (
    <>
      <section
        className="bf-panel bf-holdings-summary"
        aria-labelledby="holdings-summary-title"
      >
        <div className="bf-panel-heading">
          <div>
            <h2 id="holdings-summary-title">本批资产</h2>
            <p className="bf-observed-at">
              <span>{managed ? "所选账号" : "合成账号"} · 观察时间</span>
              <time dateTime={o.asOf}>{displayTime(o.asOf)}</time>
            </p>
          </div>
        </div>
        <dl className="metrics">
          <div>
            <dt>组合总额（USD）</dt>
            <dd>
              <strong>{usdAmount(o.totalUsd)}</strong>
            </dd>
          </div>
          <div>
            <dt>已估值小计（USD）</dt>
            <dd>
              <strong>{usdAmount(o.pricedSubtotalUsd)}</strong>
            </dd>
          </div>
        </dl>
        {o.coverage.reasons.length > 0 && (
          <Alert
            type="warning"
            showIcon
            message={displayEquitySymbols(o.coverage.reasons.join("；"))}
          />
        )}
      </section>
      <section className="bf-panel" aria-labelledby="holdings-allocation-title">
        <div className="bf-panel-heading">
          <h2 id="holdings-allocation-title">资产分布</h2>
          <Segmented
            aria-label="资产分布方式"
            value={mode}
            options={["按钱包", "按资产类别"]}
            onChange={setMode}
          />
        </div>
        <Table
          size="small"
          pagination={false}
          scroll={{ x: 600 }}
          dataSource={groups}
          columns={[
            {
              title: "分组",
              dataIndex: "key",
              render: (k: string) => names[k],
            },
            {
              title: wallets ? "钱包总额（USD）" : "类别总额（USD）",
              dataIndex: "valueUsd",
              align: "right",
              render: usdAmount,
            },
            {
              title: "已估值小计（USD）",
              dataIndex: "pricedSubtotalUsd",
              align: "right",
              render: usdAmount,
            },
            ...(groups.some((g) => g.share !== null)
              ? [
                  {
                    title: "占比",
                    dataIndex: "share",
                    align: "right",
                    render: percentage,
                  } as const,
                ]
              : []),
            {
              title: "说明",
              render: (_: unknown, r: Group) =>
                displayEquitySymbols(r.coverage.reasons.join("；")) || "完整",
            },
          ]}
        />
      </section>
      <section className="bf-panel" aria-labelledby="holdings-items-title">
        <div className="bf-panel-heading">
          <div>
            <h2 id="holdings-items-title">同批持仓明细</h2>
            <p>展开持仓查阅观察时间、价格证据和余额组成。</p>
          </div>
        </div>
        <Table
          rowKey={(i) => [i.accountId, i.wallet, i.itemKey].join("/")}
          pagination={false}
          size="small"
          scroll={{ x: 520 }}
          dataSource={[...items].sort((left, right) =>
            compareUsdDescending(left.valueUsd, right.valueUsd),
          )}
          expandable={{
            expandedRowRender: (row) => (
              <dl className="bf-holding-evidence">
                <div>
                  <dt>账号标识</dt>
                  <dd>{row.accountId}</dd>
                </div>
                <div>
                  <dt>观察时间</dt>
                  <dd>{displayTime(row.observedAt)}</dd>
                </div>
                <div>
                  <dt>合约模式</dt>
                  <dd>{row.mode || row.components?.mode || "—"}</dd>
                </div>
                <div>
                  <dt>价格证据</dt>
                  <dd>
                    {row.price
                      ? [
                          usdAmount(row.price.priceUsd) + " USD",
                          row.price.source,
                          displayTime(row.price.pricedAt),
                          row.price.path,
                          row.price.tradingDay &&
                            "交易日 " + row.price.tradingDay,
                          row.price.verifiedClose && "已核验收盘价",
                          row.price.bidPrice &&
                            "买 " + usdAmount(row.price.bidPrice),
                          row.price.askPrice &&
                            "卖 " + usdAmount(row.price.askPrice),
                        ]
                          .filter(Boolean)
                          .join(" · ")
                      : displayEquitySymbols(row.coverage.reasons.join("；")) ||
                        "—"}
                  </dd>
                </div>
                <div>
                  <dt>组成</dt>
                  <dd>
                    {Object.entries(row.components || {})
                      .map(
                        ([key, value]) =>
                          key +
                          ": " +
                          (balanceComponents.has(key)
                            ? assetAmount(value || null, row.asset)
                            : displayEquitySymbols(value ?? "")),
                      )
                      .join("；") || "—"}
                  </dd>
                </div>
              </dl>
            ),
          }}
          locale={{
            emptyText:
              o.coverage.quality === "complete"
                ? "已确认空仓"
                : "本批持仓未观察或不完整，请查看缺失原因",
          }}
          columns={[
            {
              title: "资产",
              dataIndex: "asset",
              render: (asset: string) => (
                <strong>{displayEquitySymbols(asset)}</strong>
              ),
            },
            { title: "账号", dataIndex: "accountId", render: accountLabel },
            {
              title: "数量",
              dataIndex: "quantity",
              align: "right",
              render: (_, row) => assetAmount(row.quantity, row.asset),
            },
            {
              title: "估值（USD）",
              dataIndex: "valueUsd",
              align: "right",
              onHeaderCell: () => ({ "aria-sort": "descending" }),
              render: usdAmount,
            },
            {
              title: "钱包",
              dataIndex: "wallet",
              render: (k: string) => names[k],
            },
          ]}
        />
      </section>
      {o.staleWallets.length > 0 && (
        <section className="bf-panel" aria-labelledby="holdings-stale-title">
          <div className="bf-panel-heading">
            <div>
              <h2 id="holdings-stale-title">上次观察（仅供参考）</h2>
              <p>本批总额与已估值小计仅使用本次采集。</p>
            </div>
          </div>
          <Table
            size="small"
            rowKey={(r) => r.accountId + "/" + r.wallet}
            dataSource={o.staleWallets}
            pagination={false}
            scroll={{ x: 700 }}
            columns={[
              { title: "账号", dataIndex: "accountId", render: accountLabel },
              {
                title: "钱包",
                dataIndex: "wallet",
                render: (v: string) => names[v],
              },
              {
                title: "旧观察时间",
                dataIndex: "observedAt",
                render: displayTime,
              },
              {
                title: "旧估值（USD）",
                dataIndex: "valueUsd",
                render: usdAmount,
              },
              { title: "原因", dataIndex: "reason" },
              {
                title: "持仓",
                render: (_: unknown, r: (typeof o.staleWallets)[number]) =>
                  r.items
                    .map(
                      (i) =>
                        displayEquitySymbols(i.asset) +
                        " " +
                        assetAmount(i.quantity, i.asset) +
                        " · " +
                        usdAmount(i.valueUsd) +
                        " USD",
                    )
                    .join("；"),
              },
              {
                title: "仓位",
                render: (_: unknown, r: (typeof o.staleWallets)[number]) =>
                  r.positions
                    .map(
                      (p) =>
                        p.symbol +
                        " " +
                        marketQuantity(p.quantity, p.symbol, "usdm") +
                        " · 名义价值 " +
                        marketQuoteAmount(p.notional, p.symbol, "usdm"),
                    )
                    .join("；"),
              },
            ]}
          />
        </section>
      )}
      {managed && (
        <Positions
          accountIds={accountIds}
          batchId={o.batchId}
          complete={o.coverage.quality === "complete"}
        />
      )}
    </>
  );
}
