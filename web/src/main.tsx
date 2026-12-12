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
import { Workspace } from "./features/holdings/Workspace";
import { AccountsPage } from "./features/accounts/AccountsPage";
import { Login, LoginSecurity } from "./features/auth/Auth";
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

  const reload = useCallback(() => {
    setMode("loading");
    setRevision((n) => n + 1);
  }, []);
  const onUnauthorized = useCallback(() => setMode("login"), []);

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

  return (
    <WorkspaceAmountFormats onUnauthorized={onUnauthorized}>
      <ConfigProvider theme={bifrostTheme}>
        <div className="bf-workspace-shell" ref={workspace}>
          <TopBar
            items={visiblePages}
            activeHref={current.href}
            onLinkClick={followWorkspaceLink}
          />
          {current.href === "/" ? (
            <DashboardPage navigation={null} onUnauthorized={onUnauthorized} />
          ) : current.href === "/latest" ? (
            <main className="frame secondary-page collection-page">
              <Workspace
                mode={mode}
                location={location}
                onUnauthorized={onUnauthorized}
              />
            </main>
          ) : (
            <main className="frame secondary-page">
              <h1>{current.label}</h1>
              {current.href === "/security" ? (
                <LoginSecurity onLogout={onUnauthorized} />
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
