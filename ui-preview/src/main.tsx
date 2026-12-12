import { useEffect, useState } from "react";
import { createRoot } from "react-dom/client";
import { AmountFormattersContext } from "../../web/src/shared/AmountFormattersContext";
import { createAmountFormatters } from "../../web/src/shared/displayAmount";
import { allAccounts } from "../../web/src/features/dashboard/model";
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
  positions: "合约仓位",
  replay: "交易重放",
  accounts: "账号管理",
  security: "登录安全",
  login: "登录工作区",
};
type Page = keyof typeof pages;
const navigation = ["dashboard", "holdings", "accounts", "security"] as const;
const scenarios = {
  complete: "完整",
  "missing-price": "缺价",
  "missing-flows": "缺流水",
  empty: "空数据",
  error: "采集失败",
};
type Scenario = keyof typeof scenarios;

function currentPage(): Page {
  const slug = location.hash.slice(2);
  return Object.hasOwn(pages, slug) ? (slug as Page) : "dashboard";
}

function usePage(signedIn: boolean) {
  const [page, setPage] = useState(currentPage);
  useEffect(() => {
    const change = () => {
      if (!signedIn && currentPage() !== "login") {
        history.replaceState(null, "", "#/login");
      }
      setPage(currentPage());
      window.scrollTo(0, 0);
    };
    window.addEventListener("hashchange", change);
    change();
    return () => window.removeEventListener("hashchange", change);
  }, [signedIn]);
  useEffect(() => {
    document.title = pages[page] + " · 离线原型";
  }, [page]);
  return page;
}

function App() {
  const [signedIn, setSignedIn] = useState(true);
  const route = usePage(signedIn);
  const page = signedIn ? route : "login";
  const [registry, setRegistry] = useState(accountsInitial);
  const addedAccounts = registry.slice(accountsInitial.length).map((item) => ({
    id: String(item.id - 1),
    name: item.name + " · " + item.exchange,
  }));
  const disabled = registry.filter((item) => !item.enabled).map((item) => String(item.id - 1));
  function changeSession(active: boolean) {
    setSignedIn(active);
    location.hash = active ? "/dashboard" : "/login";
  }
  const [scenario, setScenario] = useState<Scenario>("complete");
  const [account, onAccount] = useState<string>(allAccounts);
  const collection = page === "holdings" || page === "positions" || page === "replay";
  const identity = page === "accounts" || page === "security" || page === "login";
  const active = collection ? "holdings" : page;
  function openReplay() {
    onAccount("0");
    setScenario("complete");
    location.hash = "/replay";
  }
  return (
    <AmountFormattersContext.Provider value={previewAmounts}>
      {page !== "login" && (
        <header className="topbar">
          <div className="frame flex flex-wrap items-center justify-between">
            <nav aria-label="工作台导航" className="flex">
              {navigation.map((key) => (
                <a href={"#/" + key} key={key} aria-current={active === key ? "page" : undefined}>
                  {pages[key]}
                </a>
              ))}
            </nav>
            {identity ? (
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
          </div>
        </header>
      )}
      <main className={page === "login" ? "login-frame" : "frame workspace"}>
        {page === "dashboard" &&
          (scenario === "empty" || scenario === "error" ? (
            <>
              <h1>资产分析</h1>
              <div className="panel padded blank-state" role="status">
                <h2>{scenario === "empty" ? "暂无采集快照" : "本次采集失败"}</h2>
                <p className="muted">
                  {scenario === "empty"
                    ? "首次采集后即可查看资产和历史走势。"
                    : "暂时无法读取钱包数据，请重新采集。"}
                </p>
                <button className="primary" onClick={() => setScenario("complete")}>
                  {scenario === "empty" ? "模拟首次采集" : "重新采集"}
                </button>
              </div>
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
          account={account}
          onAccount={onAccount}
          addedAccounts={addedAccounts}
          disabled={disabled}
          onCollected={() => setScenario("complete")}
        />
        <Identity
          page={identity ? page : null}
          onReplay={openReplay}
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
