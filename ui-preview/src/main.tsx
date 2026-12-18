import { useEffect, useState } from "react";
import { createRoot } from "react-dom/client";
import { AmountFormattersContext } from "../../web/src/shared/AmountFormattersContext";
import { createAmountFormatters } from "../../web/src/shared/displayAmount";
import { allAccounts } from "../../web/src/features/dashboard/model";
import { Button, Panel, TopBar } from "../../web/src/shared/ui/components";
import { AccountReplayLink } from "../../web/src/shared/ui/accounts/AccountViews";
import {
  accountReplayOrigin,
  changeReplaySelection,
  followAccountReplayReturn,
} from "../../web/src/features/replay/accountReplayNavigation";
import { subscribeWorkspaceLocation } from "../../web/src/workspaceNavigation";
import "./base.css";
import { Overview } from "./Overview";
import { Collection } from "./Collection";
import { Identity, accountsInitial } from "./Identity";

const previewAmounts = createAmountFormatters({
  cashDigits: { USD: 2 },
  holdingQuotePreference: [],
  markets: { spot: {}, usdm: {} },
});

const pages = {
  dashboard: "资产分析",
  holdings: "最新采集",
  prices: "价格明细",
  positions: "合约仓位",
  replay: "交易重放",
  accounts: "账号管理",
  security: "登录安全",
  login: "登录工作区",
};
type Page = keyof typeof pages;
const navigation = (["dashboard", "holdings", "accounts", "security"] as const).map((key) => ({
  href: "#/" + key,
  label: pages[key],
}));
const scenarios = {
  complete: "完整",
  "missing-price": "缺价",
  "missing-flows": "缺流水",
  "independent-history": "独立快照收益",
  empty: "空数据",
  error: "采集失败",
};
type Scenario = keyof typeof scenarios;

function currentPage(hash: string): Page {
  const slug = hash.slice(2).split("?", 1)[0];
  return Object.hasOwn(pages, slug) ? (slug as Page) : "dashboard";
}

function usePage(signedIn: boolean) {
  const [hash, setHash] = useState(() => location.hash);
  const page = currentPage(hash);
  useEffect(() => {
    const change = () => {
      if (!signedIn && currentPage(location.hash) !== "login") {
        history.replaceState(null, "", "#/login");
      }
      const nextHash = location.hash;
      setHash(nextHash);
      if (currentPage(nextHash) !== "accounts" || !accountReplayOrigin()) window.scrollTo(0, 0);
    };
    const unsubscribe = subscribeWorkspaceLocation(change);
    change();
    return unsubscribe;
  }, [signedIn]);
  useEffect(() => {
    document.title = pages[page] + " · 离线原型";
  }, [page]);
  const params = new URLSearchParams(hash.split("?")[1]);
  return { page, replayAccountId: page === "replay" ? params.get("accountId") : null };
}

function App() {
  const [signedIn, setSignedIn] = useState(true);
  const { page: route, replayAccountId } = usePage(signedIn);
  const page = signedIn ? route : "login";
  const [registry, setRegistry] = useState(accountsInitial);
  const addedAccounts = registry.slice(accountsInitial.length).map((item) => ({
    id: String(item.id - 1),
    name: item.name + " · " + item.exchange,
  }));
  const disabled = registry.filter((item) => !item.enabled).map((item) => String(item.id - 1));
  function changeSession(active: boolean) {
    history.pushState(null, "", active ? "#/dashboard" : "#/login");
    setSignedIn(active);
  }
  const [scenario, setScenario] = useState<Scenario>("complete");
  const [account, onAccount] = useState<string>(allAccounts);
  const collection = page === "holdings" || page === "prices" || page === "positions" || page === "replay";
  const identity = page === "accounts" || page === "security" || page === "login";
  const active = collection ? "holdings" : page;
  const linkedAccount = replayAccountId === "0" ? replayAccountId : undefined;
  const replayOrigin = page === "replay" ? accountReplayOrigin() : undefined;
  return (
    <AmountFormattersContext.Provider value={previewAmounts}>
      {page !== "login" && (
        <TopBar
          items={navigation}
          onLogout={() => changeSession(false)}
          activeHref={"#/" + active}
          end={identity ? (
            <small className="muted">离线示例</small>
          ) : (
            <div className="scenarios flex items-center" role="group" aria-label="示例场景">
              <small className="muted">离线示例</small>
              {(Object.keys(scenarios) as Scenario[]).map((key) => (
                <button key={key} aria-pressed={scenario === key} onClick={() => setScenario(key)}>
                  {scenarios[key]}
                </button>
              ))}
            </div>
          )}
        />
      )}
      <main className={page === "login" ? "login-frame" : "frame workspace"}>
        {page === "dashboard" &&
          (scenario === "empty" || scenario === "error" ? (
            <>
              <h1>资产分析</h1>
              <Panel as="div" className="blank-state" role="status">
                <h2>{scenario === "empty" ? "暂无采集快照" : "本次采集失败"}</h2>
                <p className="muted">
                  {scenario === "empty"
                    ? "首次采集后即可查看资产和历史走势。"
                    : "暂时无法读取钱包数据，请重新采集。"}
                </p>
                <Button variant="primary" onClick={() => setScenario("complete")}>
                  {scenario === "empty" ? "模拟首次采集" : "重新采集"}
                </Button>
              </Panel>
            </>
          ) : (
            <Overview
              addedAccounts={addedAccounts}
              scenario={scenario}
              account={account}
              onAccount={onAccount}
            />
          ))}
        <Collection
          page={collection ? page : null}
          scenario={scenario}
          account={linkedAccount ?? account}
          onAccount={(next) => {
            onAccount(next);
            if (linkedAccount) changeReplaySelection("#/replay");
          }}
          replayReturn={
            replayOrigin && (
              <AccountReplayLink
                href="#/accounts"
                onClick={(event) => followAccountReplayReturn(event, replayOrigin)}
              >
                返回账号管理
              </AccountReplayLink>
            )
          }
          addedAccounts={addedAccounts}
          disabled={disabled}
          onCollected={() => setScenario("complete")}
        />
        <Identity
          page={identity ? page : null}
          onReplay={() => setScenario("complete")}
          accounts={registry}
          setAccounts={setRegistry}
          onSession={changeSession}
        />
      </main>
    </AmountFormattersContext.Provider>
  );
}

const root = document.getElementById("root");
if (root) createRoot(root).render(<App />);
