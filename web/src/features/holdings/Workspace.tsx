import { useEffect, useRef, useState } from "react";
import { Alert, Select } from "antd";
import {
  accounts,
  activeSync,
  refresh,
  sync,
  RequestError,
} from "../../api/snapshots";
import type { Account, SyncStatus, Wallet } from "../../api/snapshots";
import { displayTime } from "../../shared/displayTime";
import { maskDiagnostic, useAmountsHidden } from "../../shared/amountPrivacy";
import {
  accountLabel,
  orderedScopes,
  scopeLabel,
} from "../../shared/accountScopes";
import { Latest } from "./Latest";
import { useCollectionProgress } from "./useCollectionProgress";
import { CollectionProgress } from "./CollectionProgress";
import { CollectionPriceDetails } from "./CollectionPriceDetails";
import { LiveCollectionDiagnostics } from "./LiveCollectionDiagnostics";
import { Replay } from "../replay/Replay";
import {
  accountReplayOrigin,
  navigateAccountReplayWorkspace,
  followAccountReplayReturn,
} from "../replay/accountReplayNavigation";
import { followWorkspaceLink } from "../../workspaceNavigation";
import { AccountReplayLink } from "../../shared/ui/accounts/AccountViews";
import type { CollectionTab } from "./CollectionLayout";
import {
  collectionTabs,
  CollectionChip,
  CollectionTable,
  CollectionToolbar,
} from "./CollectionLayout";
import { Button, Panel } from "../../shared/ui/components";

type CollectionMode = "readonly" | "synthetic" | "snapshot";

export function collectionHref(tab: CollectionTab, accountId: string | null) {
  const query = new URLSearchParams();
  if (tab !== "holdings") query.set("tab", tab);
  if (accountId !== null) query.set("accountId", accountId);
  return query.size ? "/latest?" + query : "/latest";
}

function workspaceTabs(mode: CollectionMode, accountId: string | null) {
  return collectionTabs
    .filter(
      ({ page }) =>
        page === "holdings" ||
        (page === "prices" && mode !== "snapshot") ||
        (page === "positions" && mode !== "snapshot") ||
        mode === "readonly",
    )
    .map((tab) => ({
      ...tab,
      href: collectionHref(tab.page, accountId),
    }));
}

const retryReasons = new Map([
  ["timeout", "请求超时"],
  ["upstream_unavailable", "交易所服务暂不可用"],
  ["connection_interrupted", "交易所连接中断或响应未收全"],
  ["rate_limited", "交易所限频"],
  ["exchange_banned", "交易所暂时封禁请求"],
  ["permission_denied", "只读权限不足或凭据无效"],
  ["invalid_response", "交易所响应无效"],
  ["request_failed", "持仓请求失败"],
  ["window_expired", "采集窗口已截止"],
  ["cooldown_unavailable", "无法确认交易所冷却状态"],
]);
const retryStages = new Map([
  ["binance_clock", "币安服务器时间"],
  ["spot_balance", "现货余额"],
  ["spot_earn_reconciliation", "现货与赚币余额核对"],
  ["funding_balance", "资金余额"],
  ["funding_wallet_detail", "资金钱包明细"],
  ["bstocks_directory", "bStocks 标的目录"],
  ["equity_directory", "股票标的目录"],
  ["equity_quote", "股票报价"],
  ["earn_flexible", "活期赚币"],
  ["earn_locked", "定期赚币"],
  ["earn_fixed_bills", "定期赚币账单"],
  ["futures_config", "合约账户配置"],
  ["futures_balance", "合约账户余额"],
  ["futures_positions", "合约仓位"],
  ["okx_account_config", "OKX 账户配置"],
  ["trading_balance", "交易账户余额"],
  ["trading_positions", "交易仓位"],
  ["valuation_reference", "估值参考"],
]);
const syncStates: Record<SyncStatus["state"], string> = {
  running: "采集中",
  succeeded: "采集成功",
  partial: "部分完成",
  failed: "采集失败",
  interrupted: "采集中断",
  skipped: "已跳过",
};
const incompleteReasons: Partial<Record<SyncStatus["state"], string>> = {
  partial: "本批钱包或仓位数据不完整",
  failed: "本批钱包采集失败，请检查只读权限和网络",
  interrupted: "本批采集在完成前中断",
  skipped: "本批跳过该钱包",
};
const syncReadError = "刷新状态读取失败，请重新读取。";
const reusedMessage = "正在复用已有刷新任务。";

function statusLabel(row: SyncStatus) {
  if (row.state !== "running") return syncStates[row.state];
  switch (row.requestPhase) {
    case "queued":
      return "等待请求";
    case "requesting":
      return row.retryCount ? "重试中" : "请求中";
    case "waiting":
      return "等待重试";
    default:
      return syncStates.running;
  }
}

function retryDetail(row: SyncStatus) {
  if (!row.retryReason) return "—";
  return [
    retryReasons.get(row.retryReason) ?? "持仓请求失败",
    row.retryStage && retryStages.get(row.retryStage),
    row.retryPage && `第 ${row.retryPage} 页`,
  ]
    .filter(Boolean)
    .join(" · ");
}

function statusDetail(row: SyncStatus) {
  const detail = [
    row.reason && (retryReasons.get(row.reason) ?? row.reason),
    row.positionReason,
  ]
    .filter(Boolean)
    .join("；");
  return detail || incompleteReasons[row.state] || "—";
}

function enabledSelection(accounts: Account[], selected: string[]) {
  return accounts.filter(
    (account) =>
      !account.disabledAt &&
      (!selected.length || selected.includes(account.id)),
  );
}

function scopeKey(row: SyncStatus) {
  return row.accountId + "/" + row.wallet;
}

function updateProgress(previous: SyncStatus[], updates: SyncStatus[]) {
  const rows = new Map(previous.map((row) => [scopeKey(row), row]));
  for (const row of updates) rows.set(scopeKey(row), row);
  return [...rows.values()];
}

export function Workspace({
  mode,
  requestedTab,
  linkedAccountId,
  onUnauthorized,
}: {
  mode: CollectionMode;
  requestedTab: string | null;
  linkedAccountId: string | null;
  onUnauthorized: () => void;
}) {
  const managed = mode !== "snapshot";
  const tabs = workspaceTabs(mode, linkedAccountId);
  const tab =
    tabs.find(({ page }) => page === requestedTab)?.page ?? "holdings";
  const amountsHidden = useAmountsHidden();
  const diagnosticText = (text: string) =>
    amountsHidden ? maskDiagnostic(text) : text;
  const [items, setItems] = useState<Account[]>([]);
  const [accountsReady, setAccountsReady] = useState(false);
  const [selection, setSelected] = useState<string[]>([]);
  const replayOrigin = tab === "replay" ? accountReplayOrigin() : undefined;
  const linkedAccount = items.find(({ id }) => id === linkedAccountId);
  const linkedAccountUnavailable = linkedAccountId !== null && !linkedAccount;
  const selected =
    linkedAccountId === null
      ? selection
      : linkedAccount
        ? [linkedAccount.id]
        : [];
  const replayAccount =
    selected.length === 1
      ? items.find(({ id }) => id === selected[0])
      : undefined;
  const [wallets, setWallets] = useState<Wallet[] | null>(null);
  const [version, setVersion] = useState(0);
  const [progressRevision, refreshProgress] = useState(0);
  const [error, setError] = useState("");
  const [statuses, setStatuses] = useState<SyncStatus[]>([]);
  const [latestBatchId, setLatestBatchId] = useState<string | null>(null);
  const [latestStatuses, setLatestStatuses] = useState<{
    batchId: string;
    rows: SyncStatus[];
  }>();
  const [rowRefresh, setRowRefresh] = useState(false);
  const [tasks, setTasks] = useState<string[]>([]);
  const [manualBatchIds, setManualBatchIds] = useState<string[]>([]);
  const [sending, setSending] = useState(false);
  const sendingRef = useRef(false);
  const refreshAccounts = linkedAccountUnavailable
    ? []
    : enabledSelection(items, selected);
  const refreshScopes = orderedScopes(
    refreshAccounts.flatMap((account) => account.wallets),
  );
  const selectedScopes = wallets?.filter((wallet) =>
    refreshScopes.includes(wallet),
  );
  const canCollect = (selectedScopes ?? refreshScopes).length > 0;
  const accountLabels = new Map(
    items.map((account) => [account.id, accountLabel(account)]),
  );
  const selectedStatuses = (rows: SyncStatus[]) =>
    linkedAccountUnavailable
      ? []
      : selected.length
        ? rows.filter((row) => selected.includes(row.accountId))
        : rows;
  const selectedTrackedStatuses = selectedStatuses(statuses);
  const activeBatchIds = new Set(
    selectedTrackedStatuses
      .filter((row) => row.state === "running" && tasks.includes(row.batchId))
      .map((row) => row.batchId),
  );
  const activeStatuses = selectedTrackedStatuses.filter((row) =>
    activeBatchIds.has(row.batchId),
  );
  const batchStatuses = selectedStatuses(
    latestStatuses?.batchId === latestBatchId ? latestStatuses.rows : [],
  );
  // 手动采集结果或未完成任务应继续显示，最新持仓快照可能指向其他批次。
  const keepTrackedStatuses = selectedTrackedStatuses.some(
    ({ batchId, state }) =>
      manualBatchIds.includes(batchId) ||
      (state !== "succeeded" && state !== "running"),
  );
  const visibleStatuses =
    rowRefresh && selectedTrackedStatuses.length
      ? selectedTrackedStatuses
      : activeStatuses.length
        ? activeStatuses
        : keepTrackedStatuses || !batchStatuses.length
          ? selectedTrackedStatuses
          : batchStatuses;

  function selectAccounts(ids: string[]) {
    setSelected(ids);
    if (linkedAccountId !== null)
      navigateAccountReplayWorkspace(collectionHref(tab, null));
    setLatestBatchId(null);
    if (!tasks.length) {
      setStatuses([]);
      setRowRefresh(false);
    }
    const scopes = new Set(
      enabledSelection(items, ids).flatMap((account) => account.wallets),
    );
    setWallets(
      (current) => current?.filter((wallet) => scopes.has(wallet)) ?? null,
    );
  }

  useEffect(() => {
    if (!managed) return;
    const c = new AbortController();
    accounts(c.signal)
      .then((next) => {
        if (c.signal.aborted) return;
        setItems(next);
        setAccountsReady(true);
        setError((current) =>
          current === "账号列表读取失败，请重试。" ? "" : current,
        );
      })
      .catch((e: unknown) => {
        if (c.signal.aborted) return;
        if (e instanceof RequestError && e.status === 401) onUnauthorized();
        else setError("账号列表读取失败，请重试。");
      });
    return () => c.abort();
  }, [managed, version, onUnauthorized]);
  useEffect(() => {
    if (!managed || linkedAccountUnavailable) return;
    const c = new AbortController();
    let timer: ReturnType<typeof setTimeout>;
    async function poll() {
      try {
        if (!tasks.length) {
          const rows = await activeSync(c.signal);
          if (c.signal.aborted) return;
          if (rows.length) {
            setRowRefresh(false);
            setStatuses(rows);
            setTasks((current) => [
              ...new Set([...current, ...rows.map((row) => row.batchId)]),
            ]);
          } else {
            timer = setTimeout(() => void poll(), 5000);
          }
          return;
        }
        const rows = (
          await Promise.all(tasks.map((id) => sync(id, c.signal)))
        ).flat();
        if (c.signal.aborted) return;
        setStatuses((previous) =>
          rowRefresh ? updateProgress(previous, rows) : rows,
        );
        setError((current) => (current === syncReadError ? "" : current));
        if (rows.some((r) => r.state === "running"))
          timer = setTimeout(() => void poll(), 1000);
        else {
          setTasks([]);
          setError((current) => (current === reusedMessage ? "" : current));
          setVersion((v) => v + 1);
        }
      } catch (error: unknown) {
        if (c.signal.aborted) return;
        if (error instanceof RequestError && error.status === 401) {
          onUnauthorized();
          return;
        }
        if (tasks.length) {
          setError(syncReadError);
          timer = setTimeout(() => void poll(), 5000);
        } else if (!(
          error instanceof RequestError &&
          (error.status === 404 || error.code === "invalid_batch")
        )) {
          timer = setTimeout(() => void poll(), 5000);
        }
      }
    }
    void poll();
    return () => {
      c.abort();
      clearTimeout(timer);
    };
  }, [
    managed,
    linkedAccountUnavailable,
    tasks,
    rowRefresh,
    version,
    onUnauthorized,
  ]);
  useEffect(() => {
    if (!managed || linkedAccountUnavailable || !latestBatchId) return;
    const c = new AbortController();
    sync(latestBatchId, c.signal)
      .then((rows) => {
        if (!c.signal.aborted)
          setLatestStatuses({ batchId: latestBatchId, rows });
      })
      .catch(() => {
        if (!c.signal.aborted) setLatestStatuses(undefined);
      });
    return () => c.abort();
  }, [managed, linkedAccountUnavailable, latestBatchId]);
  function canRefreshRow(row: SyncStatus) {
    return (
      row.state !== "running" &&
      refreshAccounts.some(
        (account) =>
          account.id === row.accountId && account.wallets.includes(row.wallet),
      )
    );
  }

  async function request(target?: SyncStatus) {
    if (sendingRef.current || !(target ? canRefreshRow(target) : canCollect))
      return;
    sendingRef.current = true;
    setError("");
    setSending(true);
    try {
      const result = target
        ? await refresh([target.accountId], [target.wallet])
        : await refresh(
            refreshAccounts.map(({ id }) => id),
            selectedScopes,
          );
      if (!result.length) setError("本次选择没有可采集的钱包。");
      else {
        const batchIds = result.map((row) => row.batchId);
        setManualBatchIds(batchIds);
        refreshProgress((current) => current + 1);
        setRowRefresh(!!target);
        const started: SyncStatus[] = result.map((row) => ({
          ...row,
          state: "running",
          lastSuccessAt: null,
          reason: null,
        }));
        setStatuses((previous) =>
          target
            ? updateProgress(
                visibleStatuses === batchStatuses ? batchStatuses : previous,
                started,
              )
            : started,
        );
        setTasks((current) => [...new Set([...current, ...batchIds])]);
        if (result.some((r) => r.state === "already_running"))
          setError(reusedMessage);
      }
    } catch (error: unknown) {
      if (error instanceof RequestError && error.status === 401)
        onUnauthorized();
      else setError("无法开始刷新，请确认账号已启用并重试。");
    } finally {
      sendingRef.current = false;
      setSending(false);
    }
  }
  const canSummarizeProgress =
    visibleStatuses.length > 0 &&
    !selectedTrackedStatuses.length &&
    !error &&
    visibleStatuses.every(
      (row) =>
        row.state === "succeeded" &&
        !row.reason &&
        !row.positionReason &&
        !row.retryCount &&
        !row.retryReason &&
        !row.retryStage &&
        !row.retryPage &&
        !row.requestPhase &&
        !row.nextRetryAt,
    );
  const progressTable = visibleStatuses.length > 0 && (
    <CollectionTable
      title="采集进度"
      columns={[
        "账号",
        "钱包",
        "状态",
        "重试次数",
        "请求失败原因",
        "下次重试",
        "说明",
        "操作",
      ]}
      numeric={[3]}
      empty="暂无采集任务"
    >
      {visibleStatuses.map((row) => (
        <tr key={[row.batchId, row.accountId, row.wallet].join("/")}>
          <td>{accountLabels.get(row.accountId) ?? row.accountId}</td>
          <td>{scopeLabel(row.wallet)}</td>
          <td>
            <CollectionChip
              tone={
                row.state === "succeeded"
                  ? "good"
                  : row.state === "running"
                    ? "info"
                    : "bad"
              }
            >
              {statusLabel(row)}
            </CollectionChip>
          </td>
          <td className="collection-number">{row.retryCount ?? "—"}</td>
          <td className="collection-reason">
            {diagnosticText(retryDetail(row))}
          </td>
          <td>
            {row.state === "running" &&
            row.requestPhase === "waiting" &&
            row.nextRetryAt ? (
              <time dateTime={row.nextRetryAt}>
                {displayTime(row.nextRetryAt)}
              </time>
            ) : (
              "—"
            )}
          </td>
          <td className="collection-reason">
            {diagnosticText(statusDetail(row))}
          </td>
          <td>
            <Button
              variant="link"
              disabled={sending || !canRefreshRow(row)}
              aria-label={`重新采集 ${accountLabels.get(row.accountId) ?? row.accountId} ${scopeLabel(row.wallet)}`}
              onClick={() => void request(row)}
            >
              重新采集
            </Button>
          </td>
        </tr>
      ))}
    </CollectionTable>
  );
  const progressUnavailable =
    linkedAccountUnavailable && (accountsReady || Boolean(error));
  const pricesOnly = tab === "prices" && progressUnavailable;
  const progress = useCollectionProgress({
    enabled: managed && (!linkedAccountUnavailable || pricesOnly),
    pricesOnly,
    includePriceDetails: tab === "prices",
    selected,
    revision: version + progressRevision,
    onUnauthorized,
  });
  const controls = managed && (
    <CollectionToolbar
      label="采集范围"
      canCollect={canCollect}
      busy={sending}
      onRead={() => {
        if (!tasks.length) {
          setStatuses([]);
          setRowRefresh(false);
        }
        setVersion((v) => v + 1);
      }}
      onCollect={() => void request()}
      filters={
        <>
          <label className="collection-field collection-account">
            <span className="muted">账号范围</span>
            <Select
              mode="multiple"
              allowClear
              aria-label="账号范围"
              placeholder={linkedAccountUnavailable ? "请选择账号" : "全部账号"}
              value={selected}
              onChange={selectAccounts}
              options={items.map((a) => ({
                value: a.id,
                label: accountLabel(a),
              }))}
            />
          </label>
          <label className="collection-field collection-wallet">
            <span className="muted">刷新钱包</span>
            <Select
              mode="multiple"
              allowClear
              aria-label="刷新钱包"
              placeholder={
                wallets === null ? "所选启用账号的全部钱包" : "请选择钱包"
              }
              disabled={refreshScopes.length === 0}
              value={selectedScopes?.map((wallet) => "wallet/" + wallet) ?? []}
              onChange={(values) =>
                setWallets(
                  values.includes("all")
                    ? null
                    : values.map((value) => value.slice("wallet/".length)),
                )
              }
              options={[
                { value: "all", label: "全部可采集钱包" },
                ...refreshScopes.map((wallet) => ({
                  value: "wallet/" + wallet,
                  label: scopeLabel(wallet),
                })),
              ]}
            />
          </label>
        </>
      }
    >
      <CollectionProgress
        {...progress}
        quantityUnavailable={progressUnavailable}
        pricesUnavailable={progressUnavailable && !pricesOnly}
      />
      {activeStatuses.length > 0 && (
        <p className="bf-panel-note" role="status">
          正在跟踪采集进度…
        </p>
      )}
      {error && !(linkedAccountUnavailable && error === syncReadError) && (
        <Alert type="info" message={error} />
      )}
      {canSummarizeProgress ? (
        <details className="collection-progress">
          <summary>
            <span>{visibleStatuses.length} 项采集成功</span>
            <span className="collection-progress-link">采集明细</span>
          </summary>
          {progressTable}
        </details>
      ) : (
        progressTable
      )}
    </CollectionToolbar>
  );
  let replay;
  if (tab === "replay") {
    if (replayAccount?.features.tradeReplay) {
      replay = (
        <Replay
          key={replayAccount.id}
          account={replayAccount}
          onUnauthorized={onUnauthorized}
        />
      );
    } else {
      let message = "交易重放需要选择单个账号。";
      if (replayAccount) {
        message =
          replayAccount.provider === "okx"
            ? "OKX 暂未接入交易重放。"
            : "所选账号暂未接入交易重放。";
      } else if (linkedAccountUnavailable && accountsReady) {
        message = "所选账号不可用，请重新选择。";
      } else if (!accountsReady && !error) {
        message = "正在读取账号…";
      }
      replay = (
        <Panel padded className="collection-state" aria-live="polite">
          <h2>交易重放</h2>
          <p className="muted">{message}</p>
        </Panel>
      );
    }
  }
  return (
    <Latest
      tab={tab}
      tabs={tabs}
      onTabClick={(event) =>
        followWorkspaceLink(event, navigateAccountReplayWorkspace)
      }
      controls={controls}
      diagnostics={
        managed &&
        tab === "holdings" &&
        !linkedAccountUnavailable && (
          <LiveCollectionDiagnostics
            accounts={items}
            selected={selected}
            revision={version}
            onUnauthorized={onUnauthorized}
          />
        )
      }
      priceDetails={
        tab === "prices" && (
          <CollectionPriceDetails
            round={progress.prices}
            error={progress.error}
            revision={version}
            onUnauthorized={onUnauthorized}
          />
        )
      }
      replay={replay}
      replayReturn={
        replayOrigin && (
          <AccountReplayLink
            href="/accounts"
            onClick={(event) => followAccountReplayReturn(event, replayOrigin)}
          >
            返回账号管理
          </AccountReplayLink>
        )
      }
      accountIds={linkedAccountUnavailable ? null : selected}
      revision={version}
      accountNames={items}
      onBatchChange={setLatestBatchId}
      onUnauthorized={onUnauthorized}
    />
  );
}
