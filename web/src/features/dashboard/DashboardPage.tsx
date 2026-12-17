import { useEffect, useMemo, useState } from "react";
import type { ReactNode } from "react";
import { Alert, Button } from "antd";
import { accounts, RequestError } from "../../api/snapshots";
import type { Account } from "../../api/snapshots";
import {
  historyCalendar,
  historyDay,
  historyWindow,
  latestOverview,
} from "../../api/dashboard";
import { latestValuation } from "../../api/valuation";
import { Dashboard } from "./Dashboard";
import {
  allAccounts,
  matchesAccount,
  selectedAccountIds,
  shanghaiDate,
} from "./model";
import type {
  Calendar,
  Daily,
  DashboardSelection,
  Overview,
  Performance,
} from "./model";
import { accountLabel } from "../../shared/accountScopes";

type Load<T> =
  | { state: "ready"; data: T; key: string }
  | {
      state: "error" | "unauthorized" | "running" | "anchor_expired";
      key: string;
    };

function observe<T>(
  pending: Promise<T>,
  signal: AbortSignal,
  key: string,
  set: (load: Load<T>) => void,
  handleError?: (error: unknown) => boolean,
) {
  pending
    .then((data) => {
      if (!signal.aborted) set({ state: "ready", data, key });
    })
    .catch((error: unknown) => {
      if (!signal.aborted && !handleError?.(error)) {
        set({
          state:
            error instanceof RequestError && error.status === 401
              ? "unauthorized"
              : error instanceof RequestError &&
                  error.status === 409 &&
                  error.code === "valuation_anchor_expired"
                ? "anchor_expired"
                : "error",
          key,
        });
      }
    });
}

function current<T>(load: Load<T> | undefined, key: string) {
  return load?.key === key ? load : undefined;
}

function data<T>(load: Load<T> | undefined) {
  return load?.state === "ready" ? load.data : null;
}

function historyNotice(
  result: Load<unknown> | undefined,
  label: string,
  waiting: boolean,
  onRetry: () => void,
) {
  if (result?.state === "error" || result?.state === "anchor_expired") {
    return (
      <div className="overview-read-status" role="alert">
        <span>{label}读取失败</span>
        <Button size="small" onClick={onRetry}>
          重新读取
        </Button>
      </div>
    );
  }
  if (!result && waiting) {
    return (
      <p className="overview-read-status" role="status">
        正在读取{label}…
      </p>
    );
  }
  return null;
}

export function DashboardPage({
  onUnauthorized,
  independentSnapshots = false,
}: {
  navigation?: ReactNode;
  independentSnapshots?: boolean;
  onUnauthorized: () => void;
}) {
  const [localDate, setLocalDate] = useState(shanghaiDate);
  const [requestedSelection, setSelection] = useState<DashboardSelection>({
    account: allAccounts,
    range: 30,
    month: "",
  });
  const [revision, setRevision] = useState(0);
  const [todayRevision, retryToday] = useState(0);
  const [performanceRevision, retryPerformance] = useState(0);
  const [calendarRevision, retryCalendar] = useState(0);
  const [accountResult, setAccounts] = useState<Load<Account[]>>();
  const [accountLookup, setAccountLookup] = useState<Load<Account[]>>();
  const [overview, setOverview] =
    useState<Load<(Overview & { batchId?: string }) | null>>();
  const [today, setToday] = useState<Load<Daily>>();
  const [performance, setPerformance] = useState<Load<Performance>>();
  const [calendar, setCalendar] = useState<Load<Calendar>>();

  const { account: accountId, range } = requestedSelection;
  const dayKey = JSON.stringify([
    accountId,
    independentSnapshots ? null : localDate,
    revision,
    independentSnapshots,
  ]);
  const accountKey = String(revision);
  const currentAccounts = current(accountResult, accountKey);
  const currentAccountLookup = current(accountLookup, accountKey);
  const currentOverview = current(overview, dayKey);
  const accountList = data(currentAccounts);
  const readyOverview = data(currentOverview);
  const batchId = readyOverview?.batchId;
  const historyAnchor = independentSnapshots
    ? readyOverview?.independent
    : undefined;
  const latestDate = historyAnchor
    ? shanghaiDate(new Date(historyAnchor.asOf))
    : localDate;
  const maxMonth = latestDate.slice(0, 7);
  const month = requestedSelection.month || maxMonth;
  const selection = { ...requestedSelection, month };
  const historyKey = JSON.stringify([
    dayKey,
    batchId,
    historyAnchor?.targetAt,
    historyAnchor?.asOf,
    historyAnchor?.valuationId,
  ]);
  const todayHistoryAvailable = !independentSnapshots || Boolean(historyAnchor);
  const todayKey = [historyKey, todayRevision].join("/");
  const performanceKey = [historyKey, range, performanceRevision].join("/");
  const calendarKey = [historyKey, month, calendarRevision].join("/");
  const currentToday = current(today, todayKey);
  const currentPerformance = current(performance, performanceKey);
  const currentCalendar = current(calendar, calendarKey);
  const excludedAccountIds = readyOverview?.excludedAccountIds ?? [];
  const coverageAccounts = new Map(
    [...(data(currentAccountLookup) ?? []), ...(accountList ?? [])]
      .filter(({ alias }) => alias.trim())
      .map((account) => [account.id, account]),
  );
  const needsAccountLookup = [
    ...excludedAccountIds,
    ...(readyOverview?.accounts.map(({ id }) => id) ?? []),
  ].some((id) => !coverageAccounts.has(id));
  const accountName = (id: string) => {
    const account = coverageAccounts.get(id);
    return account ? accountLabel(account) : `名称未识别（ID ${id}）`;
  };
  const ids = useMemo(
    () => selectedAccountIds(accountId, accountList),
    [accountId, accountList],
  );
  const overviewSettled =
    currentOverview?.state === "ready" ||
    currentOverview?.state === "error" ||
    currentAccounts?.state === "error";
  const activeAccounts =
    accountList?.filter((account) => matchesAccount(accountId, account)) ?? [];
  const minMonth = activeAccounts.reduce((earliest, account) => {
    const start = shanghaiDate(new Date(account.enabledFrom)).slice(0, 7);
    return start < earliest ? start : earliest;
  }, maxMonth);

  function select(next: DashboardSelection) {
    if (!independentSnapshots) setLocalDate(shanghaiDate());
    setSelection({ ...next, month: next.month === maxMonth ? "" : next.month });
  }

  function reload() {
    select(selection);
    setRevision((value) => value + 1);
  }

  useEffect(() => {
    const controller = new AbortController();
    observe(
      accounts(controller.signal),
      controller.signal,
      accountKey,
      setAccounts,
    );
    return () => controller.abort();
  }, [accountKey]);

  useEffect(() => {
    if (!accountList || !ids) return;
    const controller = new AbortController();
    const names = new Map(
      accountList.map((account) => [account.id, accountLabel(account)]),
    );
    let retry: number | undefined;
    const readOverview = () => {
      observe(
        independentSnapshots
          ? latestValuation(controller.signal, ids, names)
          : latestOverview(controller.signal, ids, names),
        controller.signal,
        dayKey,
        setOverview,
        (error) => {
          if (
            !(error instanceof RequestError) ||
            error.status !== 409 ||
            error.code !== "batch_running"
          )
            return false;
          setOverview({ state: "running", key: dayKey });
          retry = window.setTimeout(readOverview, 1000);
          return true;
        },
      );
    };
    readOverview();
    return () => {
      controller.abort();
      window.clearTimeout(retry);
    };
  }, [ids, accountList, dayKey, independentSnapshots]);

  useEffect(() => {
    if (!readyOverview || !needsAccountLookup) return;
    const controller = new AbortController();
    observe(
      accounts(controller.signal),
      controller.signal,
      accountKey,
      setAccountLookup,
    );
    return () => controller.abort();
  }, [accountKey, needsAccountLookup, readyOverview]);

  useEffect(() => {
    if (!overviewSettled || !ids || !todayHistoryAvailable) return;
    const controller = new AbortController();
    observe(
      historyDay(controller.signal, ids, latestDate, batchId, historyAnchor),
      controller.signal,
      todayKey,
      setToday,
    );
    return () => controller.abort();
  }, [
    ids,
    batchId,
    historyAnchor,
    todayKey,
    latestDate,
    overviewSettled,
    todayHistoryAvailable,
  ]);

  useEffect(() => {
    if (!overviewSettled || !ids) return;
    const controller = new AbortController();
    observe(
      historyWindow(controller.signal, ids, range, batchId, historyAnchor),
      controller.signal,
      performanceKey,
      setPerformance,
    );
    return () => controller.abort();
  }, [ids, batchId, historyAnchor, range, performanceKey, overviewSettled]);

  useEffect(() => {
    if (!overviewSettled || !ids) return;
    const controller = new AbortController();
    observe(
      historyCalendar(controller.signal, ids, month, batchId, historyAnchor),
      controller.signal,
      calendarKey,
      setCalendar,
    );
    return () => controller.abort();
  }, [ids, batchId, historyAnchor, month, calendarKey, overviewSettled]);

  const results = [
    currentAccounts,
    currentOverview,
    currentToday,
    currentPerformance,
    currentCalendar,
  ];
  const unauthorized =
    currentAccountLookup?.state === "unauthorized" ||
    results.some((result) => result?.state === "unauthorized");
  useEffect(() => {
    if (unauthorized) onUnauthorized();
  }, [unauthorized, onUnauthorized]);

  const problems = [
    [currentAccounts, "账号列表"],
    [currentOverview, independentSnapshots ? "资产估值" : "最新采集"],
  ] as const;
  const failed = problems
    .filter(([result]) => result?.state === "error")
    .map(([, label]) => label);
  const pending =
    !currentAccounts || !currentOverview || currentOverview.state === "running";
  const historyAvailable = currentAccounts?.state === "ready" && Boolean(ids);
  const historyWaiting = historyAvailable || !currentAccounts;

  return (
    <Dashboard
      notices={
        failed.length > 0 ? (
          <Alert
            className="dashboard-notice"
            type="error"
            showIcon
            message={failed.join("、") + "读取失败"}
            action={
              <Button size="small" onClick={reload}>
                重新读取
              </Button>
            }
          />
        ) : pending ? (
          <p className="dashboard-notice" role="status">
            {currentOverview?.state === "running"
              ? "正在采集，结束后自动读取…"
              : "正在读取看板…"}
          </p>
        ) : undefined
      }
      selection={selection}
      onSelect={select}
      accounts={(accountList ?? []).map((account) => ({
        id: account.id,
        name: accountLabel(account),
        provider: account.provider,
        providerName: account.providerName,
      }))}
      coverageAccounts={coverageAccounts}
      overview={
        readyOverview && {
          ...readyOverview,
          accounts: readyOverview.accounts.map((row) =>
            row.name === row.id ? { ...row, name: accountName(row.id) } : row,
          ),
        }
      }
      overviewMissing={currentOverview?.state === "ready" && !readyOverview}
      excludedAccountNames={excludedAccountIds.map(accountName)}
      historicalSummaries={overviewSettled && !batchId && !historyAnchor}
      today={data(currentToday)}
      todayDetailDisabled={!historyAvailable || !todayHistoryAvailable}
      performance={data(currentPerformance)}
      calendar={data(currentCalendar)}
      todayNotice={historyNotice(
        currentToday,
        "今日明细",
        historyAvailable && todayHistoryAvailable,
        currentToday?.state === "anchor_expired"
          ? reload
          : () => retryToday((value) => value + 1),
      )}
      performanceNotice={historyNotice(
        currentPerformance,
        "收益走势",
        historyWaiting,
        currentPerformance?.state === "anchor_expired"
          ? reload
          : () => retryPerformance((value) => value + 1),
      )}
      calendarNotice={historyNotice(
        currentCalendar,
        "日历",
        historyWaiting,
        currentCalendar?.state === "anchor_expired"
          ? reload
          : () => retryCalendar((value) => value + 1),
      )}
      minMonth={minMonth}
      latestDate={latestDate}
    />
  );
}
