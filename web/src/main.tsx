import {
  StrictMode,
  useCallback,
  useEffect,
  useLayoutEffect,
  useRef,
  useState,
} from "react";
import { createRoot } from "react-dom/client";
import { ConfigProvider } from "antd";
import { collectionHref, Workspace } from "./features/holdings/Workspace";
import { navigateAccountReplayWorkspace } from "./features/replay/accountReplayNavigation";
import { AccountsPage } from "./features/accounts/AccountsPage";
import { Login, LoginSecurity, logout } from "./features/auth/Auth";
import { WorkspaceAmountFormats } from "./features/auth/WorkspaceAmountFormats";
import { DashboardPage } from "./features/dashboard/DashboardPage";
import { Badge, Button, Panel, TopBar } from "./shared/ui/components";
import { bifrostTheme } from "./theme";
import {
  followWorkspaceLink,
  useWorkspaceLocation,
} from "./workspaceNavigation";
import "./style.css";

type Mode =
  "loading" | "login" | "error" | "readonly" | "synthetic" | "snapshot";

const pages = [
  { href: "/", label: "资产分析" },
  { href: "/latest", label: "最新采集" },
  { href: "/accounts", label: "账号管理" },
  { href: "/security", label: "登录安全" },
];
const snapshotPages = pages.filter(
  ({ href }) => href === "/latest" || href === "/security",
);

function App() {
  const [mode, setMode] = useState<Mode>("loading");
  const [independentSnapshots, setIndependentSnapshots] = useState(false);
  const [revision, setRevision] = useState(0);
  const location = useWorkspaceLocation();
  const pathname = location.split(/[?#]/, 1)[0].replace(/\/$/, "") || "/";
  const authorized =
    mode === "readonly" || mode === "synthetic" || mode === "snapshot";
  const visiblePages = mode === "snapshot" ? snapshotPages : pages;
  const current =
    visiblePages.find(({ href }) => href === pathname) ?? visiblePages[0];
  const currentPath = authorized ? current.href : null;
  const workspace = useRef<HTMLDivElement>(null);
  const previousPath = useRef<string | null>(null);

  const [logoutState, setLogoutState] = useState<"idle" | "pending" | "failed">(
    "idle",
  );
  const loggingOut = logoutState === "pending";
  const logoutInFlight = useRef(false);
  const reload = useCallback(() => {
    setLogoutState("idle");
    setMode("loading");
    setRevision((n) => n + 1);
  }, []);
  const onUnauthorized = useCallback(() => setMode("login"), []);

  // 两个入口共享请求，切换工作区页面不会取消正在进行的退出。
  async function signOut() {
    if (logoutInFlight.current) return;
    logoutInFlight.current = true;
    setLogoutState("pending");
    try {
      await logout();
      onUnauthorized();
      setLogoutState("idle");
    } catch {
      setLogoutState("failed");
    } finally {
      logoutInFlight.current = false;
    }
  }

  useLayoutEffect(() => {
    if (
      currentPath &&
      previousPath.current &&
      currentPath !== previousPath.current
    ) {
      const main = workspace.current?.querySelector("main");
      if (main) {
        main.tabIndex = -1;
        main.focus({ preventScroll: true });
      }
      window.scrollTo(0, 0);
    }
    previousPath.current = currentPath;
  }, [currentPath]);

  useEffect(() => {
    const controller = new AbortController();
    fetch("/api/v1/capabilities", {
      cache: "no-store",
      signal: controller.signal,
    })
      .then(async (response) => {
        if (controller.signal.aborted) return;
        if (response.status === 401) {
          setMode("login");
          return;
        }
        if (!response.ok) {
          setMode("error");
          return;
        }
        const result: unknown = await response.json();
        if (controller.signal.aborted) return;
        if (
          result &&
          typeof result === "object" &&
          "mode" in result &&
          (result.mode === "readonly" ||
            result.mode === "synthetic" ||
            result.mode === "snapshot")
        ) {
          setIndependentSnapshots(
            "independentSnapshots" in result &&
              result.independentSnapshots === true,
          );
          setMode(result.mode);
        } else setMode("error");
      })
      .catch(() => {
        if (!controller.signal.aborted) setMode("error");
      });
    return () => controller.abort();
  }, [revision]);

  useEffect(() => {
    function revalidate(event: PageTransitionEvent) {
      if (event.persisted) reload();
    }
    window.addEventListener("pageshow", revalidate);
    return () => window.removeEventListener("pageshow", revalidate);
  }, [reload]);

  if (!authorized)
    return (
      <ConfigProvider theme={bifrostTheme}>
        <main className="frame secondary-page">
          {mode === "login" ? (
            <Login onLogin={reload} />
          ) : (
            <Panel padded className="flex flex-wrap items-center gap-3">
              {mode === "loading" ? (
                <Badge role="status">正在读取工作区…</Badge>
              ) : (
                <>
                  <span role="alert">工作区读取失败</span>
                  <Button variant="primary" onClick={reload}>
                    重新读取
                  </Button>
                </>
              )}
            </Panel>
          )}
        </main>
      </ConfigProvider>
    );

  const collectionParams = new URL(location, window.location.href).searchParams;
  const inCollection = current.href === "/latest";
  const linkedAccountId =
    inCollection && mode === "readonly"
      ? collectionParams.get("accountId")
      : null;
  const collectionHome = collectionHref("holdings", linkedAccountId);
  const navigation =
    linkedAccountId === null
      ? visiblePages
      : visiblePages.map((page) =>
          page.href === "/latest" ? { ...page, href: collectionHome } : page,
        );

  return (
    <WorkspaceAmountFormats onUnauthorized={onUnauthorized}>
      <ConfigProvider theme={bifrostTheme}>
        <div className="bf-workspace-shell" ref={workspace}>
          <TopBar
            items={navigation}
            onLogout={signOut}
            loggingOut={loggingOut}
            logoutFailed={logoutState === "failed"}
            activeHref={inCollection ? collectionHome : current.href}
            onLinkClick={(event) =>
              followWorkspaceLink(
                event,
                inCollection && event.currentTarget.pathname === "/latest"
                  ? navigateAccountReplayWorkspace
                  : undefined,
              )
            }
          />
          {current.href === "/" ? (
            <DashboardPage
              navigation={null}
              onUnauthorized={onUnauthorized}
              independentSnapshots={independentSnapshots}
            />
          ) : current.href === "/latest" ? (
            <main className="frame secondary-page collection-page">
              <Workspace
                mode={mode}
                requestedTab={collectionParams.get("tab")}
                linkedAccountId={linkedAccountId}
                onUnauthorized={onUnauthorized}
              />
            </main>
          ) : (
            <main className="frame secondary-page">
              <h1>{current.label}</h1>
              {current.href === "/security" ? (
                <LoginSecurity
                  onUnauthorized={onUnauthorized}
                  onLogout={signOut}
                  loggingOut={loggingOut}
                />
              ) : (
                <AccountsPage
                  onUnauthorized={onUnauthorized}
                  replayAvailable={mode === "readonly"}
                />
              )}
            </main>
          )}
        </div>
      </ConfigProvider>
    </WorkspaceAmountFormats>
  );
}

const root = document.getElementById("root");
if (root)
  createRoot(root).render(
    <StrictMode>
      <App />
    </StrictMode>,
  );
