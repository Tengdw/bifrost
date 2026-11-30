import { useEffect, useState } from "react";
import type { ReactNode } from "react";
import { displayPrecision } from "../../api/displayPrecision";
import { RequestError } from "../../api/snapshots";
import {
  AmountFormattersContext,
  fallbackAmounts,
  OkxAmountFormattersContext,
} from "../../shared/AmountFormattersContext";
import { createAmountFormatters } from "../../shared/displayAmount";

const refreshInterval = 24 * 60 * 60_000;
const retryInterval = 60_000;
const requestTimeout = 10_000;

function useDisplayFormats(
  provider: "binance" | "okx",
  onUnauthorized: () => void,
) {
  const [formats, setFormats] = useState(fallbackAmounts);

  useEffect(() => {
    const lifetime = new AbortController();
    let pending = false;
    let hasRules = false;
    let timer: number | undefined;
    let nextCheckAt = 0;

    function scheduleCheck(delay: number) {
      window.clearTimeout(timer);
      timer = window.setTimeout(refresh, delay);
    }

    async function refresh() {
      if (pending || document.hidden) return;
      const remaining = nextCheckAt - Date.now();
      if (remaining > 0) {
        scheduleCheck(remaining);
        return;
      }
      window.clearTimeout(timer);
      pending = true;
      const signal = AbortSignal.any([
        lifetime.signal,
        AbortSignal.timeout(requestTimeout),
      ]);
      try {
        const precision = await displayPrecision(provider, signal);
        if (!signal.aborted) {
          setFormats(createAmountFormatters(precision));
          hasRules = true;
        }
      } catch (error) {
        // 读失败时沿用最近一份已验证规则，下次刷新再试。
        if (
          !signal.aborted &&
          error instanceof RequestError &&
          error.status === 401
        ) {
          onUnauthorized();
        }
      } finally {
        pending = false;
        if (!lifetime.signal.aborted) {
          const delay = hasRules ? refreshInterval : retryInterval;
          nextCheckAt = Date.now() + delay;
          scheduleCheck(delay);
        }
      }
    }

    void refresh();
    document.addEventListener("visibilitychange", refresh);
    window.addEventListener("online", refresh);
    return () => {
      lifetime.abort();
      window.clearTimeout(timer);
      document.removeEventListener("visibilitychange", refresh);
      window.removeEventListener("online", refresh);
    };
  }, [provider, onUnauthorized]);
  return formats;
}

export function WorkspaceAmountFormats({
  children,
  onUnauthorized,
}: {
  children: ReactNode;
  onUnauthorized: () => void;
}) {
  const binanceFormats = useDisplayFormats("binance", onUnauthorized);
  const okxFormats = useDisplayFormats("okx", onUnauthorized);
  return (
    <AmountFormattersContext.Provider value={binanceFormats}>
      <OkxAmountFormattersContext.Provider value={okxFormats}>
        {children}
      </OkxAmountFormattersContext.Provider>
    </AmountFormattersContext.Provider>
  );
}
