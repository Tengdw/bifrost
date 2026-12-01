import { useEffect, useState } from "react";
import { Alert, Button, Select, Table } from "antd";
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

export function Workspace() {
  const amountsHidden = useAmountsHidden();
  const diagnosticText = (text: string) =>
    amountsHidden ? maskDiagnostic(text) : text;
  const [items, setItems] = useState<Account[]>([]);
  const [selected, setSelected] = useState<string[]>([]);
  const [wallets, setWallets] = useState<Wallet[]>([]);
  const [version, setVersion] = useState(0);
  const [error, setError] = useState("");
  const [statuses, setStatuses] = useState<SyncStatus[]>([]);
  const [latestBatchId, setLatestBatchId] = useState<string | null>(null);
  const [latestStatuses, setLatestStatuses] = useState<{
    batchId: string;
    rows: SyncStatus[];
  }>();
  const [tasks, setTasks] = useState<string[]>([]);
  const [sending, setSending] = useState(false);
  const refreshAccounts = enabledSelection(items, selected);
  const refreshScopes = orderedScopes(
    refreshAccounts.flatMap((account) => account.wallets),
  );
  const selectedScopes = wallets.filter((wallet) =>
    refreshScopes.includes(wallet),
  );
  const accountLabels = new Map(
    items.map((account) => [account.id, accountLabel(account)]),
  );
  const selectedStatuses = (rows: SyncStatus[]) =>
    selected.length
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
  const visibleStatuses = activeStatuses.length
    ? activeStatuses
    : selectedStatuses(
        latestStatuses?.batchId === latestBatchId
          ? latestStatuses.rows
          : statuses.filter((row) => row.batchId === latestBatchId),
      );

  function selectAccounts(ids: string[]) {
    setSelected(ids);
    setLatestBatchId(null);
    const scopes = new Set(
      enabledSelection(items, ids).flatMap((account) => account.wallets),
    );
    setWallets((current) => current.filter((wallet) => scopes.has(wallet)));
  }

  useEffect(() => {
    const c = new AbortController();
    accounts(c.signal)
      .then((next) => {
        if (!c.signal.aborted) setItems(next);
      })
      .catch((e: unknown) => {
        if (!c.signal.aborted)
          setError(
            e instanceof RequestError && e.status === 401
              ? "会话已过期，请重新登录。"
              : "账号列表读取失败，请重试。",
          );
      });
    return () => c.abort();
  }, [version]);
  useEffect(() => {
    const c = new AbortController();
    let timer: ReturnType<typeof setTimeout>;
    async function poll() {
      try {
        if (!tasks.length) {
          const rows = await activeSync(c.signal);
          if (c.signal.aborted) return;
          if (rows.length) {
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
        setStatuses(rows);
        setError((current) => (current === syncReadError ? "" : current));
        if (rows.some((r) => r.state === "running"))
          timer = setTimeout(() => void poll(), 1000);
        else {
          setTasks([]);
          setVersion((v) => v + 1);
        }
      } catch (error: unknown) {
        if (c.signal.aborted) return;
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
  }, [tasks, version]);
  useEffect(() => {
    if (!latestBatchId) return;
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
  }, [latestBatchId]);
  async function request() {
    setError("");
    setSending(true);
    try {
      const ids = refreshAccounts.map(({ id }) => id);
      if (!ids.length) {
        setError("请先绑定或选择已启用账号。");
        return;
      }
      const result = await refresh(
        ids,
        selectedScopes.length ? selectedScopes : undefined,
      );
      if (!result.length) setError("本次选择没有可采集的钱包。");
      else {
        setStatuses(
          result.map((row) => ({
            ...row,
            state: "running",
            lastSuccessAt: null,
            reason: null,
          })),
        );
        setTasks((current) => [
          ...new Set([...current, ...result.map((row) => row.batchId)]),
        ]);
        if (result.some((r) => r.state === "already_running"))
          setError("正在复用已有刷新任务。");
      }
    } catch {
      setError("无法开始刷新，请确认账号已启用并重试。");
    } finally {
      setSending(false);
    }
  }
  return (
    <>
      <section className="bf-panel" aria-labelledby="collection-controls-title">
        <div className="bf-panel-heading">
          <div>
            <h2 id="collection-controls-title">采集范围</h2>
            <p>选择需要查看的账号，以及本次采集的钱包。</p>
          </div>
        </div>
        <div className="controls">
          <label>
            账号范围
            <Select
              mode="multiple"
              allowClear
              aria-label="账号范围"
              placeholder="全部账号"
              value={selected}
              onChange={selectAccounts}
              options={items.map((a) => ({
                value: a.id,
                label: accountLabel(a),
              }))}
            />
          </label>
          <label>
            刷新钱包
            <Select
              mode="multiple"
              allowClear
              aria-label="刷新钱包"
              placeholder="所选启用账号的全部钱包"
              disabled={refreshScopes.length === 0}
              value={selectedScopes}
              onChange={setWallets}
              options={refreshScopes.map((value) => ({
                value,
                label: scopeLabel(value),
              }))}
            />
          </label>
          <div className="bf-actions">
            <Button
              type="primary"
              loading={sending}
              disabled={refreshScopes.length === 0}
              onClick={() => void request()}
            >
              立即采集
            </Button>
            <Button
              onClick={() => {
                if (!tasks.length) setStatuses([]);
                setVersion((v) => v + 1);
              }}
            >
              重新读取
            </Button>
          </div>
        </div>
        {activeStatuses.length > 0 && (
          <p className="bf-panel-note" role="status">
            正在跟踪采集进度…
          </p>
        )}
        {error && <Alert type="info" message={error} />}
        {visibleStatuses.length > 0 && (
          <Table
            className="bf-sync-table"
            size="small"
            scroll={{ x: 880 }}
            rowKey={(r) => r.batchId + r.accountId + r.wallet}
            pagination={false}
            dataSource={visibleStatuses}
            columns={[
              {
                title: "账号",
                dataIndex: "accountId",
                render: (id: string) => accountLabels.get(id) ?? id,
              },
              {
                title: "钱包",
                dataIndex: "wallet",
                render: scopeLabel,
              },
              {
                title: "状态",
                dataIndex: "state",
                render: (_, row) => (
                  <span className="bf-status" data-state={row.state}>
                    {statusLabel(row)}
                  </span>
                ),
              },
              {
                title: "重试次数",
                dataIndex: "retryCount",
                align: "right",
                render: (count: number | undefined) => count ?? "—",
              },
              {
                title: "请求失败原因",
                key: "retryReason",
                render: (_, row) => diagnosticText(retryDetail(row)),
              },
              {
                title: "下次重试",
                dataIndex: "nextRetryAt",
                render: (at: SyncStatus["nextRetryAt"], row) =>
                  row.state === "running" &&
                  row.requestPhase === "waiting" &&
                  at ? (
                    <time dateTime={at}>{displayTime(at)}</time>
                  ) : (
                    "—"
                  ),
              },
              {
                title: "说明",
                key: "reason",
                render: (_, row) => diagnosticText(statusDetail(row)),
              },
            ]}
          />
        )}
      </section>
      <Latest
        accountIds={selected}
        revision={version}
        managed
        accountNames={items}
        onBatchChange={setLatestBatchId}
      />
    </>
  );
}
