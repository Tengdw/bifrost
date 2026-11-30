import { useEffect, useRef, useState } from "react";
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
import { Dashboard } from "./Dashboard";
import { allAccounts, shanghaiDate } from "./model";
import type { Calendar, Daily, DashboardSelection, Performance } from "./model";

type Load<T> =
  | { state: "ready"; data: T; key: string }
  | { state: "error" | "unauthorized" | "running"; key: string };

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

export function DashboardPage({
  navigation,
  onUnauthorized,
}: {
  navigation: ReactNode;
  onUnauthorized: () => void;
}) {
  const [latestDate, setLatestDate] = useState(shanghaiDate);
  const maxMonth = latestDate.slice(0, 7);
  const [selection, setSelection] = useState<DashboardSelection>({
    account: allAccounts,
    range: 30,
    month: maxMonth,
  });
  const [revision, setRevision] = useState(0);
  const lastRefresh = useRef(Date.now());
  const [accountResult, setAccounts] = useState<Load<Account[]>>();
  const [overview, setOverview] =
    useState<Load<Awaited<ReturnType<typeof latestOverview>>>>();
  const [today, setToday] = useState<Load<Daily>>();
  const [performance, setPerformance] = useState<Load<Performance>>();
  const [calendar, setCalendar] = useState<Load<Calendar>>();

  const accountId = selection.account;
  const { range, month } = selection;
  const dayKey = [accountId, latestDate, revision].join("/");
  const performanceKey = [dayKey, range].join("/");
  const calendarKey = [dayKey, month].join("/");
  const currentAccounts = current(accountResult, String(revision));
  const currentOverview = current(overview, dayKey);
  const currentToday = current(today, dayKey);
  const currentPerformance = current(performance, performanceKey);
  const currentCalendar = current(calendar, calendarKey);
  const accountList = data(currentAccounts);
  const batchId = data(currentOverview)?.batchId;
  const overviewSettled =
    currentOverview?.state === "ready" ||
    currentOverview?.state === "error" ||
    currentAccounts?.state === "error";
  const activeAccounts =
    accountList?.filter(
      (account) => account.id === accountId || accountId === allAccounts,
    ) ?? [];
  const minMonth = activeAccounts.reduce((earliest, account) => {
    const start = shanghaiDate(new Date(account.enabledFrom)).slice(0, 7);
    return start < earliest ? start : earliest;
  }, maxMonth);

  useEffect(() => {
    function updateDate() {
      const date = shanghaiDate();
      if (date === latestDate) return;
      setLatestDate(date);
      setSelection((value) =>
        value.month === latestDate.slice(0, 7)
          ? { ...value, month: date.slice(0, 7) }
          : value,
      );
    }
    const nextDay = Date.parse(latestDate + "T16:00:00Z");
    const timeout = window.setTimeout(
      updateDate,
      Math.max(0, nextDay - Date.now()),
    );
    function refreshIfVisible() {
      if (document.hidden) return;
      updateDate();
      const now = Date.now();
      if (now - lastRefresh.current < 1000) return;
      lastRefresh.current = now;
      setRevision((value) => value + 1);
    }
    const interval = window.setInterval(refreshIfVisible, 15 * 60 * 1000);
    window.addEventListener("focus", refreshIfVisible);
    document.addEventListener("visibilitychange", refreshIfVisible);
    return () => {
      window.clearTimeout(timeout);
      window.clearInterval(interval);
      window.removeEventListener("focus", refreshIfVisible);
      document.removeEventListener("visibilitychange", refreshIfVisible);
    };
  }, [latestDate]);

  useEffect(() => {
    const controller = new AbortController();
    observe(
      accounts(controller.signal),
      controller.signal,
      String(revision),
      setAccounts,
    );
    return () => controller.abort();
  }, [revision]);

  useEffect(() => {
    if (!accountList) return;
    const controller = new AbortController();
    const ids = accountId === allAccounts ? [] : [accountId];
    const names = new Map(
      accountList.map((account) => [account.id, account.alias]),
    );
    let retry: number | undefined;
    function readOverview() {
      observe(
        latestOverview(controller.signal, ids, names),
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
    }
    readOverview();
    return () => {
      controller.abort();
      window.clearTimeout(retry);
    };
  }, [accountId, accountList, dayKey]);

  useEffect(() => {
    if (!overviewSettled) return;
    const controller = new AbortController();
    observe(
      historyDay(
        controller.signal,
        accountId === allAccounts ? [] : [accountId],
        latestDate,
        batchId,
      ),
      controller.signal,
      dayKey,
      setToday,
    );
    return () => controller.abort();
  }, [accountId, batchId, dayKey, latestDate, overviewSettled]);

  useEffect(() => {
    if (!overviewSettled) return;
    const controller = new AbortController();
    observe(
      historyWindow(
        controller.signal,
        accountId === allAccounts ? [] : [accountId],
        range,
        batchId,
      ),
      controller.signal,
      performanceKey,
      setPerformance,
    );
    return () => controller.abort();
  }, [accountId, batchId, range, performanceKey, overviewSettled]);

  useEffect(() => {
    if (!overviewSettled) return;
    const controller = new AbortController();
    observe(
      historyCalendar(
        controller.signal,
        accountId === allAccounts ? [] : [accountId],
        month,
        batchId,
      ),
      controller.signal,
      calendarKey,
      setCalendar,
    );
    return () => controller.abort();
  }, [accountId, batchId, month, calendarKey, overviewSettled]);

  const results = [
    currentAccounts,
    currentOverview,
    currentToday,
    currentPerformance,
    currentCalendar,
  ];
  const unauthorized = results.some(
    (result) => result?.state === "unauthorized",
  );
  useEffect(() => {
    if (unauthorized) onUnauthorized();
  }, [unauthorized, onUnauthorized]);

  const problems = [
    [currentAccounts, "账号列表"],
    [currentOverview, "最新采集"],
    [currentToday, "今日明细"],
    [currentPerformance, "收益走势"],
    [currentCalendar, "日历"],
  ] as const;
  const failed = problems
    .filter(([result]) => result?.state === "error")
    .map(([, label]) => label);
  const pending = !failed.length && results.some((result) => !result);

  return (
    <Dashboard
      navigation={navigation}
      notices={
        failed.length > 0 ? (
          <Alert
            className="dashboard-notice"
            type="error"
            showIcon
            message={failed.join("、") + "读取失败"}
            action={
              <Button size="small" onClick={() => setRevision((n) => n + 1)}>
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
      onSelect={setSelection}
      accounts={(accountList ?? []).map((account) => ({
        id: account.id,
        name: account.alias + (account.disabledAt ? "（已停用）" : ""),
      }))}
      overview={data(currentOverview)}
      overviewMissing={
        currentOverview?.state === "ready" && !data(currentOverview)
      }
      today={data(currentToday)}
      performance={data(currentPerformance)}
      calendar={data(currentCalendar)}
      minMonth={minMonth}
      latestDate={latestDate}
    />
  );
}
