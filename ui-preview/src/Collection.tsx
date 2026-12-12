import { useEffect, useRef, useState } from "react";
import type { FormEvent, ReactNode } from "react";
import { MASKED_AMOUNT, useAmountsHidden } from "../../web/src/shared/amountPrivacy";
import { chartColors } from "./chartColors";
import { accounts, latestDate, positions } from "./data";
import type { PreviewScenario } from "./data";
import "./collection.css";

type Page = "holdings" | "positions" | "replay";
type Scenario = PreviewScenario | "empty" | "error";
type AccountIndex = 0 | 1;
type Wallet = "spot" | "funding" | "earn" | "usdm" | "trading";
type Direction = "long" | "short";
type Tone = "good" | "bad" | "info" | "neutral";
type FormatAmount = (value: number | null, digits?: number, signed?: boolean) => string;

interface CollectionProps {
  page: Page | null;
  disabled: string[];
  addedAccounts: { id: string; name: string }[];
  onCollected: () => void;
  scenario: Scenario;
  account: string;
  onAccount: (account: string) => void;
}

interface Batch {
  accounts: AccountIndex[];
  wallets: Wallet[];
}

const walletLabels: Record<Wallet, string> = {
  spot: "现货",
  funding: "资金",
  earn: "赚币",
  usdm: "合约",
  trading: "交易账户",
};
const accountWallets: Wallet[][] = [
  ["spot", "funding", "earn", "usdm"],
  ["funding", "earn", "trading"],
];
const allWallets: Wallet[] = ["spot", "funding", "earn", "usdm", "trading"];
const initialBatch: Batch = { accounts: [0, 1], wallets: allWallets };
const tabs: { page: Page; label: string }[] = [
  { page: "holdings", label: "持仓明细" },
  { page: "positions", label: "合约仓位" },
  { page: "replay", label: "交易重放" },
];
const startReplayDate = "2026-11-06";
const initialObservation = Date.parse(latestDate + "T14:30:00+08:00");
const observationClock = new Intl.DateTimeFormat("sv-SE", {
  timeZone: "Asia/Shanghai",
  dateStyle: "short",
  timeStyle: "short",
});

function numberText(value: number, digits?: number, signed = false) {
  return value.toLocaleString("en-US", {
    minimumFractionDigits: digits ?? 0,
    maximumFractionDigits: digits ?? 6,
    signDisplay: signed ? "exceptZero" : "auto",
  });
}

const observationTime = observationClock.format(initialObservation);

function Chip({ children, tone = "neutral" }: { children: ReactNode; tone?: Tone }) {
  return <span className={"collection-chip is-" + tone}>{children}</span>;
}

function WalletPicker({
  available,
  selected,
  onChange,
  disabled,
}: {
  available: Wallet[];
  selected: Wallet[];
  onChange: (wallets: Wallet[]) => void;
  disabled: boolean;
}) {
  const picker = useRef<HTMLDetailsElement>(null);
  useEffect(() => {
    function closeOutside(event: PointerEvent) {
      if (picker.current?.open && event.target instanceof Node && !picker.current.contains(event.target)) {
        picker.current.open = false;
      }
    }
    document.addEventListener("pointerdown", closeOutside);
    return () => document.removeEventListener("pointerdown", closeOutside);
  }, []);

  return (
    <div className="collection-field collection-wallet-field">
      <span className="muted" id="collection-wallet-label">
        刷新钱包
      </span>
      <details
        ref={picker}
        className="collection-wallet-picker"
        onKeyDown={(event) => {
          if (event.key === "Escape" && event.currentTarget.open) {
            event.currentTarget.open = false;
            event.currentTarget.querySelector("summary")?.focus();
          }
        }}
      >
        <summary
          id="collection-wallet-selection"
          aria-labelledby="collection-wallet-label collection-wallet-selection"
        >
          {selected.map((wallet) => walletLabels[wallet]).join("、") || "请选择钱包"}
        </summary>
        <fieldset
          className="panel collection-wallet-options"
          aria-labelledby="collection-wallet-label"
          disabled={disabled}
        >
          {available.map((wallet) => (
            <label key={wallet}>
              <input
                type="checkbox"
                checked={selected.includes(wallet)}
                onChange={(event) => {
                  const next = event.target.checked
                    ? [...selected, wallet]
                    : selected.filter((item) => item !== wallet);
                  onChange(available.filter((item) => next.includes(item)));
                }}
              />
              {walletLabels[wallet]}
            </label>
          ))}
        </fieldset>
      </details>
    </div>
  );
}

export function Collection({
  page,
  scenario,
  account,
  onAccount,
  disabled,
  addedAccounts,
  onCollected,
}: CollectionProps) {
  const amountsHidden = useAmountsHidden();
  const [walletSelection, setWalletSelection] = useState<Wallet[] | null>(null);
  const [batch, setBatch] = useState(initialBatch);
  const [pending, setPending] = useState<"read" | "collect" | null>(null);
  const [feedback, setFeedback] = useState<{ scenario: Scenario; account: string; text: string } | null>(
    null,
  );
  const [distribution, setDistribution] = useState<"wallet" | "category">("wallet");
  const [direction, setDirection] = useState<"all" | Direction>("all");
  const [replay, setReplay] = useState(initialReplay);
  const timer = useRef<ReturnType<typeof setTimeout> | null>(null);
  const accountIndices: AccountIndex[] = account === "0" ? [0] : account === "1" ? [1] : [0, 1];
  const added = addedAccounts.find((item) => item.id === account);
  const enabled = accountIndices.filter((index) => !disabled.includes(String(index)));
  const availableWallets = allWallets.filter((wallet) =>
    accountIndices.some((index) => accountWallets[index].includes(wallet)),
  );
  const refreshWallets = availableWallets.filter((wallet) =>
    enabled.some((index) => accountWallets[index].includes(wallet)),
  );
  const selectedWallets = refreshWallets.filter((wallet) => walletSelection?.includes(wallet) ?? true);

  useEffect(
    () => () => {
      if (timer.current !== null) clearTimeout(timer.current);
    },
    [],
  );

  useEffect(() => {
    setWalletSelection(null);
    setFeedback(null);
  }, [account, scenario]);
  if (!page) return null;
  function formatAmount(value: number | null, digits?: number, signed?: boolean) {
    if (value === null) return "—";
    return amountsHidden ? MASKED_AMOUNT : numberText(value, digits, signed);
  }

  function pickAccount(next: string) {
    setWalletSelection(null);
    setFeedback(null);
    onAccount(next);
  }

  function refresh(action: "read" | "collect") {
    if (pending || added || (action === "collect" && !selectedWallets.length)) return;
    setPending(action);
    setFeedback(null);
    timer.current = setTimeout(() => {
      timer.current = null;
      setPending(null);
      if (scenario === "error") {
        setFeedback({
          scenario,
          account,
          text: action === "read" ? "读取失败，请重新读取。" : "采集失败，请重试。",
        });
        return;
      }
      if (action === "collect") {
        setBatch({ accounts: enabled, wallets: selectedWallets });
        if (scenario === "empty") onCollected();
      }
      setFeedback({ scenario, account, text: action === "read" ? "已重新读取示例批次。" : "模拟采集完成。" });
    }, 400);
  }

  const operationMessage =
    pending === "read"
      ? "正在读取示例批次…"
      : pending === "collect"
        ? "正在模拟采集…"
        : feedback?.scenario === scenario && feedback.account === account
          ? feedback.text
          : "";

  return (
    <div className="collection-preview">
      <header>
        <h1>最新采集</h1>
        <p className="muted">
          观察时间：
          {scenario === "error" || scenario === "empty" || added ? "—" : "北京时间 " + observationTime}
        </p>
      </header>
      <section className="panel collection-toolbar" aria-label="采集筛选">
        <div className="between collection-toolbar-row">
          <div className="row collection-filters">
            <label className="collection-field collection-account">
              <span className="muted">账号范围</span>
              <select
                value={account}
                onChange={(event) => pickAccount(event.target.value)}
                disabled={pending !== null}
              >
                <option value="all">全部账号（已有快照）</option>
                {addedAccounts.map((item) => (
                  <option value={item.id} key={item.id}>
                    {item.name}
                  </option>
                ))}
                {accounts.map(({ id, name }) => (
                  <option key={id} value={id}>
                    {name}（已选1）
                  </option>
                ))}
              </select>
            </label>
            {!added && (
              <WalletPicker
                available={refreshWallets}
                selected={selectedWallets}
                onChange={setWalletSelection}
                disabled={pending !== null || !enabled.length}
              />
            )}
          </div>
          <div className="row collection-actions">
            <button type="button" disabled={pending !== null || !!added} onClick={() => refresh("read")}>
              重新读取
            </button>
            <button
              type="button"
              className="primary"
              disabled={pending !== null || !!added || !enabled.length || !selectedWallets.length}
              onClick={() => refresh("collect")}
            >
              立即采集
            </button>
          </div>
        </div>
        <div
          className={
            scenario === "error" && !pending ? "negative collection-operation" : "muted collection-operation"
          }
          role="status"
        >
          {added
            ? "新账号无预设采集数据。"
            : !enabled.length
              ? "账号已停用，仅可查看历史。"
              : operationMessage}
        </div>
      </section>
      <nav className="collection-tabs" aria-label="最新采集视图">
        {tabs.map((tab) => (
          <a key={tab.page} href={"#/" + tab.page} aria-current={page === tab.page ? "page" : undefined}>
            {tab.label}
          </a>
        ))}
      </nav>
      {added || scenario === "empty" ? (
        <section className="panel blank-state">
          <h2>暂无采集快照</h2>
          <p className="muted">
            {added ? "当前账号仅用于模拟绑定，请选择已有快照的账号。" : "点击立即采集，生成首批示例数据。"}
          </p>
        </section>
      ) : page === "replay" ? (
        <Replay
          account={account}
          scenario={scenario}
          query={replay}
          onQuery={setReplay}
          onChooseMain={() => pickAccount("0")}
          busy={pending !== null}
          amount={formatAmount}
        />
      ) : scenario === "error" ? (
        <section className="panel padded collection-state" role="alert">
          <h2>{page === "holdings" ? "持仓明细读取失败" : "合约仓位读取失败"}</h2>
          <p className="muted">请重新读取示例批次。</p>
        </section>
      ) : page === "holdings" ? (
        <Holdings
          indices={accountIndices}
          wallets={availableWallets}
          batch={batch}
          scenario={scenario}
          amount={formatAmount}
          distribution={distribution}
          onDistribution={setDistribution}
        />
      ) : (
        <Positions
          indices={accountIndices}
          batch={batch}
          empty={false}
          amount={formatAmount}
          direction={direction}
          onDirection={setDirection}
        />
      )}
    </div>
  );
}

function wasCollected(batch: Batch, index: AccountIndex, wallet: Wallet) {
  return (
    accountWallets[index].includes(wallet) && batch.accounts.includes(index) && batch.wallets.includes(wallet)
  );
}

function wasAccountCollected(batch: Batch, index: AccountIndex) {
  return accountWallets[index].some((wallet) => wasCollected(batch, index, wallet));
}

const contractPositions = [
  {
    index: 0,
    symbol: "BTCUSDT",
    base: "BTC",
    direction: "long",
    mode: "双向持仓",
    margin: "逐仓",
    quantity: 10,
    pnl: 2,
    notional: 600,
  },
  {
    index: 0,
    symbol: "ETHUSDT",
    base: "ETH",
    direction: "short",
    mode: "双向持仓",
    margin: "全仓",
    quantity: 100,
    pnl: -1,
    notional: 200,
  },
  {
    index: 1,
    symbol: "BTC-USDT-SWAP",
    base: "BTC",
    direction: "long",
    mode: "单向持仓",
    margin: "全仓",
    quantity: 20,
    pnl: 3.4,
    notional: 1200,
  },
] satisfies {
  index: AccountIndex;
  direction: Direction;
  symbol: string;
  base: string;
  mode: string;
  margin: string;
  quantity: number;
  pnl: number;
  notional: number;
}[];

function Positions({
  indices,
  batch,
  empty,
  amount,
  direction,
  onDirection,
}: {
  indices: AccountIndex[];
  batch: Batch;
  empty: boolean;
  amount: FormatAmount;
  direction: "all" | Direction;
  onDirection: (direction: "all" | Direction) => void;
}) {
  const hidden = useAmountsHidden();
  const observed = indices.filter((index) => wasCollected(batch, index, index === 0 ? "usdm" : "trading"));
  const missing = indices.filter((index) => !observed.includes(index));
  const rows = empty
    ? []
    : contractPositions.filter(
        (row) => observed.includes(row.index) && (direction === "all" || row.direction === direction),
      );
  return (
    <section className="panel collection-table-panel">
      <div className="padded between collection-table-heading">
        <div className="row">
          <h2>合约仓位</h2>
          <span className="muted">仓位名义价值单列，不计入组合权益。</span>
        </div>
        <div className="row">
          <select
            aria-label="仓位方向"
            value={direction}
            onChange={(event) => onDirection(event.target.value as "all" | Direction)}
          >
            <option value="all">全部方向</option>
            <option value="long">仅看多仓</option>
            <option value="short">仅看空仓</option>
          </select>
          <span className="muted">共 {rows.length} 项</span>
        </div>
      </div>
      {missing.length > 0 && (
        <div className="collection-table-note muted">
          {missing.map((index) => (
            <div key={index}>
              {accounts[index].name} ·{" "}
              {wasAccountCollected(batch, index) ? "本批未采集合约仓位" : "本批未采集"}
            </div>
          ))}
        </div>
      )}
      <CollectionTable
        title="合约仓位"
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
        empty={
          observed.length ? (empty ? "已确认无合约仓位" : "所选方向暂无合约仓位") : "本批暂无合约仓位数据"
        }
      >
        {rows.map((row) => (
          <tr key={row.index + row.symbol + row.direction}>
            <td>{accounts[row.index].name}</td>
            <td>
              <strong>{row.symbol}</strong>
            </td>
            <td>
              <Chip tone={row.direction === "long" ? "good" : "bad"}>
                {row.direction === "long" ? "多" : "空"}
              </Chip>
            </td>
            <td className="muted">{row.mode}</td>
            <td className="muted">{row.margin}</td>
            <td className="collection-mono">
              {amount(row.quantity / 1000, 3)} {row.base}
            </td>
            <td className="muted">USDT</td>
            <td className={"collection-mono " + (hidden ? "" : row.pnl > 0 ? "positive" : "negative")}>
              <strong>{amount(row.pnl, 2, true)} USDT</strong>
            </td>
            <td className="collection-mono">{amount(row.notional, 2)} USDT</td>
          </tr>
        ))}
      </CollectionTable>
    </section>
  );
}

interface Holding {
  index: AccountIndex;
  wallet: Wallet;
  symbol: string;
  cents: number | null;
  quantity: number | null;
}

const referencePriceCents: Partial<Record<string, number>> = { USDT: 99.96, ETH: 200_000 };

function holdingQuantity(index: AccountIndex, symbol: string, wallet: Wallet, cents: number | null) {
  if (symbol === "MU") return 2;
  if (index === 0 && wallet === "spot") {
    const trade = replayTrades.find((entry) => entry.wallet === "spot" && entry.asset === symbol);
    if (trade) return trade.closing / 1000;
  }
  // 策略账号交易账户的净权益单独估值，合成数据没有对应的币种持仓数量。
  const price = referencePriceCents[symbol];
  return cents === null || wallet === "trading" || !price ? null : cents / price;
}

function summarize(rows: Holding[], unobserved: boolean, observedEmpty = false) {
  const missing = rows.filter((row) => row.cents === null);
  const priced = rows.flatMap((row) => (row.cents === null ? [] : [row.cents]));
  const complete = !unobserved && !missing.length;
  const subtotal =
    complete || priced.length || observedEmpty ? priced.reduce((sum, cents) => sum + cents, 0) / 100 : null;
  return { missing, subtotal, total: complete ? subtotal : null, unobserved };
}

function Holdings({
  indices,
  wallets,
  batch,
  scenario,
  amount,
  distribution,
  onDistribution,
}: {
  indices: AccountIndex[];
  wallets: Wallet[];
  batch: Batch;
  scenario: Exclude<Scenario, "error">;
  amount: FormatAmount;
  distribution: "wallet" | "category";
  onDistribution: (distribution: "wallet" | "category") => void;
}) {
  const rows: Holding[] =
    scenario === "empty"
      ? []
      : indices.flatMap((index) =>
          positions(index, scenario).flatMap(({ wallet, symbol, cents }) => {
            const scope = wallets.find((candidate) => candidate === wallet);
            if (!scope || !wasCollected(batch, index, scope)) return [];
            return [
              { index, wallet: scope, symbol, cents, quantity: holdingQuantity(index, symbol, scope, cents) },
            ];
          }),
        );
  const uncollected = indices.filter((index) => !wasAccountCollected(batch, index));
  const coverage = wallets.map((wallet) => {
    const expected = indices.filter((index) => accountWallets[index].includes(wallet));
    const omitted = expected.filter((index) => !wasCollected(batch, index, wallet));
    return { wallet, omitted, observed: expected.length > omitted.length };
  });
  const incompleteCoverage = coverage.some(({ omitted }) => omitted.length > 0);
  const observedEmpty = scenario === "empty" && coverage.some(({ observed }) => observed);
  const summary = summarize(rows, incompleteCoverage, observedEmpty);
  const groups =
    distribution === "wallet"
      ? coverage.map(({ wallet, omitted, observed }) => ({
          key: wallet,
          label: walletLabels[wallet],
          ...summarize(
            rows.filter((row) => row.wallet === wallet),
            !!omitted.length,
            scenario === "empty" && observed,
          ),
        }))
      : [
          {
            key: "other",
            label: "其他资产",
            ...summarize(
              rows.filter((row) => row.symbol !== "MU"),
              incompleteCoverage,
              observedEmpty,
            ),
          },
          ...(indices.includes(0)
            ? [
                {
                  key: "equity",
                  label: "美股",
                  ...summarize(
                    rows.filter((row) => row.symbol === "MU"),
                    !wasCollected(batch, 0, "funding"),
                  ),
                },
              ]
            : []),
        ];
  const denominator = summary.subtotal ?? 0;
  let angle = 0;
  const stops = groups.flatMap(({ subtotal }, index) => {
    if (!subtotal || denominator <= 0) return [];
    const start = angle;
    angle += (360 * subtotal) / denominator;
    return [`${chartColors[index]} ${start}deg ${Math.min(angle, 360)}deg`];
  });
  const incompleteLabel = incompleteCoverage
    ? "部分未采集"
    : summary.missing.length
      ? "部分缺价"
      : "估值完整";
  const unobservedWallets = coverage
    .map(({ wallet, omitted }) => ({
      wallet,
      omitted: omitted.filter((index) => !uncollected.includes(index)),
    }))
    .filter(({ omitted }) => omitted.length > 0);

  return (
    <>
      <div className="collection-holdings-grid">
        <section className="panel padded collection-valuation">
          <div className="between">
            <h2>本批资产估值摘要</h2>
            <Chip tone={summary.total === null ? "bad" : "good"}>{incompleteLabel}</Chip>
          </div>
          <div className="collection-valuation-totals">
            <div>
              <span className="muted">完整总额（USD）</span>
              <div className="row collection-total-line">
                <strong className="collection-total">{amount(summary.total, 2)}</strong>
                {summary.missing.length > 0 && (
                  <Chip tone="bad">{summary.missing.map(({ symbol }) => symbol).join("、")} 缺价</Chip>
                )}
              </div>
              <p className="muted">
                {incompleteCoverage
                  ? "本批钱包覆盖不完整"
                  : summary.missing.length
                    ? "因存在未定价资产，完整总额暂不可计算"
                    : "涵盖所选账号的全部钱包"}
              </p>
            </div>
            <div>
              <span className="muted">已估值小计（USD）</span>
              <div className="collection-total-line">
                <strong className="collection-total">{amount(summary.subtotal, 2)}</strong>
              </div>
              <p className="muted">仅统计已获取有效价格的持仓</p>
            </div>
          </div>
        </section>
        <section className="panel padded">
          <div className="between">
            <h2>采集状态与估值完整性</h2>
            <strong className="collection-accent">
              {indices.length === 1 ? accounts[indices[0]].name : "全部账号"}
            </strong>
          </div>
          <div className="collection-status-list">
            <div className="between collection-status-item">
              <div>
                <span className="muted">采集状态</span>
                <p>
                  {incompleteCoverage
                    ? uncollected.length === indices.length
                      ? "所选账号暂无本批观察"
                      : "部分钱包已有本批观察"
                    : "所选账号的钱包均已采集"}
                </p>
              </div>
              <Chip tone={incompleteCoverage ? "bad" : "good"}>
                {incompleteCoverage ? "覆盖不全" : "已采集"}
              </Chip>
            </div>
            {uncollected.map((index) => (
              <p className="muted" key={index}>
                {accounts[index].name} · 本批未采集
              </p>
            ))}
            {unobservedWallets.map(({ wallet, omitted }) => (
              <p className="muted" key={wallet}>
                {omitted.map((index) => accounts[index].name).join("、")} {walletLabels[wallet]}未采集
              </p>
            ))}
            <div className="between collection-status-item">
              <div>
                <span className="muted">估值完整性</span>
                <p>
                  {summary.missing.length
                    ? summary.missing
                        .map(({ wallet, symbol }) => walletLabels[wallet] + " " + symbol)
                        .join("、") + "缺价"
                    : incompleteCoverage
                      ? "等待完整的钱包观察"
                      : "本批持仓估值完整"}
                </p>
              </div>
              <Chip tone={summary.total === null ? "bad" : "good"}>
                {summary.missing.length ? "缺价" : incompleteCoverage ? "待确认" : "完整"}
              </Chip>
            </div>
          </div>
        </section>
      </div>
      <div className="collection-holdings-grid collection-breakdown">
        <section className="panel padded">
          <div className="between">
            <h2>资产分布</h2>
            <div className="collection-switch" role="group" aria-label="资产分布维度">
              <button
                type="button"
                aria-pressed={distribution === "wallet"}
                onClick={() => onDistribution("wallet")}
              >
                钱包
              </button>
              <button
                type="button"
                aria-pressed={distribution === "category"}
                onClick={() => onDistribution("category")}
              >
                类别
              </button>
            </div>
          </div>
          <p className="muted collection-chart-note">占比按已估值小计计算，缺价持仓不计入分母</p>
          <div className="collection-chart">
            <div
              className="collection-ring"
              style={{
                background: stops.length ? "conic-gradient(" + stops.join(", ") + ")" : "var(--border)",
              }}
            >
              <div>
                <span className="muted">已估值</span>
                <strong>{amount(summary.subtotal, 0)}</strong>
              </div>
            </div>
            <ul className="collection-legend">
              {groups.map((group, index) => (
                <li key={group.key}>
                  <span className="collection-legend-label">
                    <span
                      aria-hidden="true"
                      style={{ background: group.subtotal ? chartColors[index] : "var(--border)" }}
                    />
                    {group.label}
                  </span>
                  {group.subtotal !== null && denominator > 0 ? (
                    <span>{numberText((100 * group.subtotal) / denominator, 1)}%</span>
                  ) : (
                    <span className="muted">
                      {group.missing.length ? "缺价" : group.unobserved ? "待确认" : "—"}
                    </span>
                  )}
                </li>
              ))}
            </ul>
          </div>
        </section>
        <section className="panel padded">
          <div className="between">
            <h2>{distribution === "wallet" ? "按钱包明细" : "按类别明细"}</h2>
            <span className="muted">单位：USD</span>
          </div>
          <div className="collection-group-details">
            {groups.map((group) => (
              <div className="between collection-group-row" key={group.key}>
                <div className="row">
                  <strong>{group.label}</strong>
                  {group.missing.length > 0 && <Chip tone="bad">{group.missing.length} 项缺价</Chip>}
                </div>
                {group.total === null ? (
                  <div className="row collection-group-metrics">
                    <div>
                      <span className="muted">完整金额</span>
                      <strong>—</strong>
                    </div>
                    <div>
                      <span className="muted">已估值小计</span>
                      <strong>{amount(group.subtotal, 2)}</strong>
                    </div>
                  </div>
                ) : group.total === 0 ? (
                  <Chip tone="good">已确认 {amount(0, 2)}</Chip>
                ) : (
                  <strong>{amount(group.total, 2)}</strong>
                )}
              </div>
            ))}
          </div>
        </section>
      </div>
      <section className="panel collection-table-panel">
        <div className="padded between collection-table-heading">
          <h2>同批持仓明细</h2>
          <span className="muted">共 {rows.length} 项</span>
        </div>
        <CollectionTable
          title="同批持仓明细"
          columns={["标的", "所属钱包", "数量", "估值（USD）", "状态 / 原因"]}
          numeric={[2, 3, 4]}
          empty={incompleteCoverage ? "本批暂无所选范围的持仓记录" : "本批已确认无持仓"}
        >
          {rows.map((row) => (
            <tr key={row.index + row.wallet + row.symbol}>
              <td>
                <strong>{row.wallet === "trading" ? "净权益" : row.symbol}</strong>
              </td>
              <td>
                <Chip>
                  {accounts[row.index].name} {walletLabels[row.wallet]}
                </Chip>
              </td>
              <td>
                {amount(row.quantity)}
                {row.symbol === "MU" ? " 股" : ""}
              </td>
              <td>
                <strong>{amount(row.cents === null ? null : row.cents / 100, 2)}</strong>
              </td>
              <td>
                <Chip tone={row.cents === null ? "bad" : "good"}>
                  {row.cents === null ? "缺价" : "已估值"}
                </Chip>
              </td>
            </tr>
          ))}
        </CollectionTable>
      </section>
    </>
  );
}

function CollectionTable({
  title,
  columns,
  numeric,
  empty,
  children,
}: {
  title: string;
  columns: string[];
  numeric: number[];
  empty: string;
  children: ReactNode[];
}) {
  return (
    <div className="table-scroll collection-table-scroll" tabIndex={0} role="region" aria-label={title}>
      <table>
        <thead>
          <tr>
            {columns.map((column, index) => (
              <th
                key={column}
                scope="col"
                className={numeric.includes(index) ? "collection-number" : undefined}
              >
                {column}
              </th>
            ))}
          </tr>
        </thead>
        <tbody>
          {children.length ? (
            children
          ) : (
            <tr>
              <td colSpan={columns.length} className="muted collection-table-empty">
                {empty}
              </td>
            </tr>
          )}
        </tbody>
      </table>
    </div>
  );
}

type ReplayWallet = "spot" | "usdm";

interface ReplayQuery {
  wallet: ReplayWallet;
  asset: string;
  direction: Direction;
  from: string;
  to: string;
}

interface ReplayTrade {
  id: string;
  wallet: ReplayWallet;
  asset: string;
  direction: Direction;
  pair: string;
  base: string;
  opening: number;
  closing: number;
  ordered: number;
  change: number;
  side: "buy" | "sell";
  price: number;
  fee: number;
}

const initialReplay: ReplayQuery = {
  wallet: "spot",
  asset: "BTC",
  direction: "long",
  from: startReplayDate,
  to: latestDate,
};
const replayTrades: ReplayTrade[] = [
  {
    id: "001",
    wallet: "spot",
    asset: "BTC",
    direction: "long",
    pair: "BTCUSDT",
    base: "BTC",
    opening: 1000,
    closing: 1049,
    ordered: 100,
    change: 50,
    side: "buy",
    price: 60_000,
    fee: 3,
  },
  {
    id: "002",
    wallet: "spot",
    asset: "BNB",
    direction: "long",
    pair: "BNBUSDT",
    base: "BNB",
    opening: 600,
    closing: 620,
    ordered: 20,
    change: 20,
    side: "buy",
    price: 680,
    fee: 0.01,
  },
  {
    id: "003",
    wallet: "usdm",
    asset: "BTCUSDT",
    direction: "long",
    pair: "BTCUSDT",
    base: "BTC",
    opening: 5,
    closing: 10,
    ordered: 5,
    change: 5,
    side: "buy",
    price: 60_000,
    fee: 0.15,
  },
  {
    id: "004",
    wallet: "usdm",
    asset: "ETHUSDT",
    direction: "short",
    pair: "ETHUSDT",
    base: "ETH",
    opening: 50,
    closing: 100,
    ordered: 50,
    change: 50,
    side: "sell",
    price: 2_000,
    fee: 0.05,
  },
];

function replayDay(value: string) {
  if (!/^\d{4}-\d{2}-\d{2}$/.test(value)) return NaN;
  const day = Date.parse(value + "T00:00:00Z");
  return Number.isFinite(day) && new Date(day).toISOString().slice(0, 10) === value ? day : NaN;
}

function replayValidation(query: ReplayQuery) {
  if (!/^[A-Z0-9][A-Z0-9_.-]{0,49}$/.test(query.asset)) return "请输入有效的资产或合约交易对。";
  const from = replayDay(query.from);
  const to = replayDay(query.to);
  if (!Number.isFinite(from) || !Number.isFinite(to)) return "请选择有效的起止日期。";
  if (from > to) return "结束日期须在开始日期当天或之后。";
  if ((to - from) / 86_400_000 + 1 > 90) return "按北京时间最多查询连续 90 天。";
  if (query.to > latestDate) return "结束日期须在 " + latestDate + " 当天或之前。";
  return "";
}

function Replay({
  account,
  scenario,
  query,
  onQuery,
  onChooseMain,
  busy,
  amount,
}: {
  account: string;
  scenario: Scenario;
  query: ReplayQuery;
  onQuery: (query: ReplayQuery) => void;
  onChooseMain: () => void;
  busy: boolean;
  amount: FormatAmount;
}) {
  if (account !== "0") {
    return (
      <section className="panel padded collection-state">
        <h2>交易重放</h2>
        <p className="muted">
          {account === "1"
            ? "策略账号暂未接入交易重放，请选择主账号。"
            : "交易重放需要选择单个账号，请选择主账号。"}
        </p>
        <button type="button" className="primary" onClick={onChooseMain} disabled={busy}>
          选择主账号 · 币安
        </button>
      </section>
    );
  }
  return <ReplayForm scenario={scenario} query={query} onQuery={onQuery} amount={amount} />;
}

function ReplayForm({
  scenario,
  query,
  onQuery,
  amount,
}: {
  scenario: Scenario;
  query: ReplayQuery;
  onQuery: (query: ReplayQuery) => void;
  amount: FormatAmount;
}) {
  const hidden = useAmountsHidden();
  const [draft, setDraft] = useState(query);
  const [error, setError] = useState("");

  function update(changes: Partial<ReplayQuery>) {
    setDraft((value) => ({ ...value, ...changes }));
    setError("");
  }

  function submit(event: FormEvent<HTMLFormElement>) {
    event.preventDefault();
    const next = { ...draft, asset: draft.asset.trim().toUpperCase() };
    const validation = replayValidation(next);
    setError(validation);
    if (!validation) {
      setDraft(next);
      onQuery(next);
    }
  }

  const trade =
    scenario === "empty" || scenario === "error"
      ? undefined
      : replayTrades.find(
          (entry) =>
            entry.wallet === query.wallet &&
            entry.asset === query.asset &&
            (entry.wallet === "spot" || entry.direction === query.direction),
        );
  const eventTrade = query.to === latestDate ? trade : undefined;
  // 演示观察在样本区间内每日保存。成交只发生在最后一日，区间外的起点留空。
  const opening = trade && query.from >= startReplayDate ? trade.opening : null;
  const closing = trade && query.to >= startReplayDate ? (eventTrade ? trade.closing : trade.opening) : null;
  const change = closing === null ? null : (eventTrade?.change ?? 0);
  const difference =
    opening === null || closing === null || change === null ? null : closing - opening - change;
  const title =
    query.asset +
    " 持仓核对" +
    (query.wallet === "usdm" ? (query.direction === "long" ? " · 多仓" : " · 空仓") : "");

  return (
    <>
      <section className="panel padded">
        <div className="between">
          <h2>主账号 · 持仓变动</h2>
          <span className="muted">北京时间最多连续 90 天</span>
        </div>
        <form className="collection-replay-form" onSubmit={submit} noValidate>
          <label>
            <span className="muted">钱包</span>
            <select
              value={draft.wallet}
              onChange={(event) => {
                const wallet = event.target.value as ReplayWallet;
                update({ wallet, asset: wallet === "spot" ? "BTC" : "BTCUSDT", direction: "long" });
              }}
            >
              <option value="spot">现货</option>
              <option value="usdm">U 本位合约</option>
            </select>
          </label>
          <label>
            <span className="muted">{draft.wallet === "spot" ? "资产" : "合约交易对"}</span>
            <input value={draft.asset} onChange={(event) => update({ asset: event.target.value })} />
          </label>
          {draft.wallet === "usdm" && (
            <label>
              <span className="muted">方向</span>
              <select
                value={draft.direction}
                onChange={(event) => update({ direction: event.target.value as Direction })}
              >
                <option value="long">多仓</option>
                <option value="short">空仓</option>
              </select>
            </label>
          )}
          <label>
            <span className="muted">开始日期</span>
            <input
              className="collection-mono"
              inputMode="numeric"
              placeholder="年-月-日"
              value={draft.from}
              onChange={(event) => update({ from: event.target.value })}
            />
          </label>
          <label>
            <span className="muted">结束日期</span>
            <input
              className="collection-mono"
              inputMode="numeric"
              placeholder="年-月-日"
              value={draft.to}
              onChange={(event) => update({ to: event.target.value })}
            />
          </label>
          <button className="primary collection-replay-submit" type="submit">
            查询持仓变动
          </button>
        </form>
        {error && (
          <p className="negative collection-replay-message" role="alert">
            {error}
          </p>
        )}
      </section>
      {scenario === "error" ? (
        <section className="panel padded collection-state" role="alert">
          <h2>持仓变动读取失败</h2>
          <p className="muted">请重新查询。</p>
        </section>
      ) : (
        <>
          <section className="panel padded">
            <div className="between">
              <h2>{title}</h2>
              <span className="muted">
                记录范围 {query.from} 至 {query.to}
                {closing !== null &&
                  " · 观察时间 北京时间 " + (eventTrade ? observationTime : query.to + " 14:30")}
              </span>
            </div>
            <div className="collection-replay-metrics">
              {[
                { label: "起点", value: opening, signed: false },
                { label: "终点", value: closing, signed: false },
                { label: "已解释变化", value: change, signed: true },
                { label: "待核对差额", value: difference, signed: true },
              ].map(({ label, value, signed }) => (
                <div key={label}>
                  <span className="muted">{label}</span>
                  <strong
                    className={
                      "collection-mono " +
                      (!hidden && signed && value ? (value > 0 ? "positive" : "negative") : "")
                    }
                  >
                    {value === null ? "—" : amount(value / 1000, 3, signed) + " " + trade?.base}
                  </strong>
                </div>
              ))}
            </div>
            {(!trade || closing === null) && (
              <p className="muted collection-replay-message">所选范围暂无持仓变动样本。</p>
            )}
            {closing !== null && opening === null && (
              <p className="muted collection-replay-message">开始日期缺少起点观察，待核对差额留空。</p>
            )}
          </section>
          <section className="panel collection-table-panel collection-events">
            <div className="padded between collection-table-heading">
              <div>
                <h2>订单与成交</h2>
                <p className="muted">仅成交计入持仓变化，只读记录。</p>
              </div>
              <span className="muted">共 {eventTrade ? 2 : 0} 项</span>
            </div>
            <CollectionTable
              title="订单与成交"
              columns={[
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
              ]}
              numeric={[5, 6, 7, 8, 9]}
              empty="所选范围暂无订单或成交记录"
            >
              {eventTrade
                ? [false, true].map((isFill) => {
                    return (
                      <tr key={eventTrade.id + (isFill ? "-fill" : "-order")}>
                        <td className="muted collection-mono">
                          {latestDate} 13:40:{isFill ? "15" : "12"}
                        </td>
                        <td>
                          <Chip tone={isFill ? "info" : "neutral"}>{isFill ? "成交" : "委托"}</Chip>
                        </td>
                        <td>
                          <strong>{eventTrade.pair}</strong>
                        </td>
                        <td className="muted collection-mono">
                          ORD-{latestDate.replaceAll("-", "")}-{eventTrade.id}
                        </td>
                        <td>
                          <Chip tone={eventTrade.side === "buy" ? "good" : "bad"}>
                            {eventTrade.side === "buy" ? "买入" : "卖出"}
                          </Chip>
                        </td>
                        <td className="collection-mono">
                          {amount((isFill ? Math.abs(eventTrade.change) : eventTrade.ordered) / 1000, 3)}{" "}
                          {eventTrade.base}
                        </td>
                        <td>
                          {isFill || eventTrade.ordered === Math.abs(eventTrade.change)
                            ? "已成交"
                            : "部分成交"}{" "}
                          / <span className="collection-mono">{numberText(eventTrade.price, 2)}</span>
                        </td>
                        <td className="muted collection-mono">
                          {isFill ? amount(eventTrade.fee, 2) + " USDT（报价币）" : "—"}
                        </td>
                        <td className={"collection-mono " + (!hidden && isFill ? "positive" : "muted")}>
                          {isFill ? amount(eventTrade.change / 1000, 3, true) + " " + eventTrade.base : "—"}
                        </td>
                        <td className="collection-mono">
                          {isFill && opening !== null
                            ? amount((opening + eventTrade.change) / 1000, 3) + " " + eventTrade.base
                            : "—"}
                        </td>
                      </tr>
                    );
                  })
                : []}
            </CollectionTable>
          </section>
        </>
      )}
    </>
  );
}
