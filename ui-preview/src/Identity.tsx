import { useEffect, useId, useRef, useState } from "react";
import type { Dispatch, FormEvent, ReactNode, SetStateAction } from "react";
import "./identity.css";

type IdentityPage = "accounts" | "security" | "login";
type Exchange = "币安" | "OKX";

interface IdentityProps extends AccountsProps {
  page: IdentityPage | null;
  onSession: (active: boolean) => void;
  onReplay: () => void;
}

interface Account {
  id: number;
  name: string;
  exchange: Exchange;
  enabled: boolean;
  rotatedAt?: string;
}

interface Passkey {
  id: number;
  name: string;
  addedOn: string;
  lastUsedAt?: string;
}

interface Session {
  method: string;
  startedAt: string;
}

type AccountAction = { kind: "bind" } | { kind: "rotate" | "disable"; account: Account };

export const accountsInitial: Account[] = [
  { id: 1, name: "主账号", exchange: "币安", enabled: true },
  { id: 2, name: "策略账号", exchange: "OKX", enabled: true },
];

const passkeysInitial: Passkey[] = [
  { id: 1, name: "笔记本电脑 · 指纹识别", addedOn: "2026-10-15", lastUsedAt: "2026-12-11 10:15" },
  { id: 2, name: "硬件安全密钥", addedOn: "2026-11-02", lastUsedAt: "2026-12-08 18:40" },
];

const accountScopes: Record<Exchange, string> = {
  币安: "现货、资金、赚币、合约",
  OKX: "资金、交易、赚币",
};

const actionTime = new Intl.DateTimeFormat("sv-SE", {
  timeZone: "Asia/Shanghai",
  dateStyle: "short",
  timeStyle: "short",
});

interface ConfirmDialogProps {
  title: string;
  description: string;
  actionLabel: string;
  children?: ReactNode;
  onCancel: () => void;
  onConfirm: (event: FormEvent<HTMLFormElement>) => void;
}

function ConfirmDialog({
  title,
  description,
  actionLabel,
  children,
  onCancel,
  onConfirm,
}: ConfirmDialogProps) {
  const dialog = useRef<HTMLDialogElement>(null);
  const titleId = useId();
  const descriptionId = useId();

  useEffect(() => {
    const element = dialog.current;
    if (!element) return;
    element.showModal();
    return () => element.close();
  }, []);

  useEffect(() => {
    window.addEventListener("hashchange", onCancel);
    return () => window.removeEventListener("hashchange", onCancel);
  }, [onCancel]);

  return (
    <dialog
      ref={dialog}
      className="panel identity-dialog"
      aria-labelledby={titleId}
      aria-describedby={descriptionId}
      onCancel={(event) => {
        event.preventDefault();
        onCancel();
      }}
    >
      <form method="dialog" onSubmit={onConfirm}>
        <h2 id={titleId}>{title}</h2>
        <p className="muted" id={descriptionId}>
          {description}
        </p>
        {children}
        <div className="row identity-dialog-actions">
          <button type="button" onClick={onCancel}>
            取消
          </button>
          <button type="submit" className="primary">
            {actionLabel}
          </button>
        </div>
      </form>
    </dialog>
  );
}

function Notice({ message, setMessage }: { message: string; setMessage: (message: string) => void }) {
  useEffect(() => {
    if (!message) return;
    const timer = window.setTimeout(() => setMessage(""), 2600);
    return () => window.clearTimeout(timer);
  }, [message, setMessage]);

  return (
    <div role="status" className={message ? "identity-notice" : undefined}>
      {message}
    </div>
  );
}

function Status({ active, children }: { active: boolean; children: ReactNode }) {
  return (
    <span className={`badge identity-status ${active ? "identity-status-active" : "muted"}`}>{children}</span>
  );
}

interface AccountsProps {
  accounts: Account[];
  setAccounts: Dispatch<SetStateAction<Account[]>>;
  onReplay: () => void;
}

function Accounts({ accounts, setAccounts, onReplay }: AccountsProps) {
  const [action, setAction] = useState<AccountAction>();
  const [message, setMessage] = useState("");

  function confirmAction(event: FormEvent<HTMLFormElement>) {
    event.preventDefault();
    if (!action) return;

    if (action.kind === "bind") {
      const exchange = new FormData(event.currentTarget).get("exchange") === "OKX" ? "OKX" : "币安";
      const id = accounts.length + 1;
      const name = `示例账号 ${id}`;
      setAccounts((previous) => [...previous, { id, name, exchange, enabled: true }]);
      setMessage(`已绑定「${name}」`);
    } else {
      const { account, kind } = action;
      const change = kind === "rotate" ? { rotatedAt: actionTime.format() } : { enabled: false };
      setAccounts((previous) =>
        previous.map((entry) => (entry.id === account.id ? { ...entry, ...change } : entry)),
      );
      setMessage(kind === "rotate" ? `「${account.name}」的演示凭据已轮换` : `已停用「${account.name}」`);
    }
    setAction(undefined);
  }

  return (
    <>
      <div className="between identity-heading">
        <h1>账号管理</h1>
        <button type="button" className="primary" onClick={() => setAction({ kind: "bind" })}>
          绑定只读账号
        </button>
      </div>
      <section className="panel identity-list" aria-labelledby="identity-accounts-title">
        <div className="identity-list-heading">
          <h2 id="identity-accounts-title">交易所账号</h2>
          <p className="muted">仅用于演示只读资产采集，停用账号将保留历史快照与核对记录。</p>
        </div>
        <div className="table-scroll" role="region" aria-label="交易所账号列表" tabIndex={0}>
          <table className="identity-accounts-table">
            <thead>
              <tr>
                <th scope="col">别名</th>
                <th scope="col">交易所</th>
                <th scope="col">启用状态</th>
                <th scope="col">采集范围</th>
                <th scope="col">操作</th>
              </tr>
            </thead>
            <tbody>
              {accounts.map((account) => (
                <tr key={account.id}>
                  <td>
                    <span className="identity-item-name">{account.name}</span>
                    {account.rotatedAt && (
                      <small className="muted identity-rotation">已轮换 · {account.rotatedAt}</small>
                    )}
                  </td>
                  <td>{account.exchange}</td>
                  <td>
                    <Status active={account.enabled}>{account.enabled ? "已启用" : "已停用"}</Status>
                  </td>
                  <td className="muted">{accountScopes[account.exchange]}</td>
                  <td>
                    <div className="identity-table-actions">
                      {account.id === accountsInitial[0].id && (
                        <button type="button" className="link" onClick={onReplay}>
                          持仓变动
                        </button>
                      )}
                      {account.enabled && (
                        <>
                          <button
                            type="button"
                            className="link"
                            onClick={() => setAction({ kind: "rotate", account })}
                          >
                            轮换凭据
                          </button>
                          <button
                            type="button"
                            className="link muted"
                            onClick={() => setAction({ kind: "disable", account })}
                          >
                            停用
                          </button>
                        </>
                      )}
                      {!account.enabled && account.id !== accountsInitial[0].id && (
                        <span className="muted">—</span>
                      )}
                    </div>
                  </td>
                </tr>
              ))}
            </tbody>
          </table>
        </div>
      </section>
      {action?.kind === "bind" && (
        <ConfirmDialog
          title="绑定只读账号"
          description="选择交易所，添加一个预设的演示账号。"
          actionLabel="确认绑定"
          onCancel={() => setAction(undefined)}
          onConfirm={confirmAction}
        >
          <label className="identity-field">
            交易所
            <select name="exchange" defaultValue="币安">
              <option>币安</option>
              <option>OKX</option>
            </select>
          </label>
        </ConfirmDialog>
      )}
      {action && action.kind !== "bind" && (
        <ConfirmDialog
          title={action.kind === "rotate" ? "轮换凭据" : "停用账号"}
          description={
            action.kind === "rotate"
              ? `将为「${action.account.name}」模拟轮换只读凭据，并沿用该账号的历史记录。`
              : `停用「${action.account.name}」后将停止采集，历史快照与核对记录可以继续查看。`
          }
          actionLabel={action.kind === "rotate" ? "确认轮换" : "确认停用"}
          onCancel={() => setAction(undefined)}
          onConfirm={confirmAction}
        />
      )}
      <Notice message={message} setMessage={setMessage} />
    </>
  );
}

interface SecurityProps {
  passkeys: Passkey[];
  session: Session | null;
  onAdd: () => void;
  onRemove: (id: number) => void;
  onLogout: () => void;
}

function Security({ passkeys, session, onAdd, onRemove, onLogout }: SecurityProps) {
  const [action, setAction] = useState<"add" | Passkey>();
  const [message, setMessage] = useState("");

  function confirmAction(event: FormEvent<HTMLFormElement>) {
    event.preventDefault();
    if (action === "add") {
      onAdd();
      setMessage("已添加演示 Passkey");
    } else if (action) {
      onRemove(action.id);
      setMessage(`已移除「${action.name}」`);
    }
    setAction(undefined);
  }

  return (
    <>
      <h1 className="identity-heading">登录安全</h1>
      <section className="panel identity-list" aria-labelledby="identity-passkeys-title">
        <div className="between identity-list-heading identity-passkeys-heading">
          <div>
            <h2 id="identity-passkeys-title">Passkey 管理</h2>
            <p className="muted">使用硬件密钥或设备生物识别进行无密码登录。</p>
          </div>
          <button type="button" className="primary" onClick={() => setAction("add")}>
            添加 Passkey
          </button>
        </div>
        <div className="table-scroll" role="region" aria-label="Passkey 列表" tabIndex={0}>
          <table className="identity-passkeys-table">
            <thead>
              <tr>
                <th scope="col">设备名称</th>
                <th scope="col">添加时间</th>
                <th scope="col">最近使用</th>
                <th scope="col">操作</th>
              </tr>
            </thead>
            <tbody>
              {passkeys.map((passkey) => (
                <tr key={passkey.id}>
                  <td className="identity-item-name">{passkey.name}</td>
                  <td className="muted identity-date">{passkey.addedOn}</td>
                  <td className="muted identity-date">{passkey.lastUsedAt ?? "尚未使用"}</td>
                  <td>
                    <button type="button" className="link negative" onClick={() => setAction(passkey)}>
                      移除
                    </button>
                  </td>
                </tr>
              ))}
              {passkeys.length === 0 && (
                <tr>
                  <td colSpan={4} className="muted identity-empty">
                    暂无 Passkey
                  </td>
                </tr>
              )}
            </tbody>
          </table>
        </div>
      </section>
      <section className="panel padded identity-session" aria-labelledby="identity-session-title">
        <div>
          <h2 id="identity-session-title">当前会话</h2>
          <dl className="identity-session-details">
            <div>
              <dt className="muted">登录方式</dt>
              <dd>{session?.method ?? "—"}</dd>
            </div>
            <div>
              <dt className="muted">登录时间</dt>
              <dd className="identity-date">{session ? `北京时间 ${session.startedAt}` : "—"}</dd>
            </div>
            <div>
              <dt className="muted">会话状态</dt>
              <dd>
                <Status active={session !== null}>{session ? "有效" : "已退出"}</Status>
              </dd>
            </div>
          </dl>
        </div>
        <button type="button" onClick={onLogout}>
          退出登录
        </button>
      </section>
      {action && (
        <ConfirmDialog
          title={action === "add" ? "添加 Passkey" : "移除 Passkey"}
          description={
            action === "add"
              ? "添加一个预设的演示设备，体验 Passkey 登录。"
              : `移除「${action.name}」后，该设备将无法再用于 Passkey 登录。`
          }
          actionLabel={action === "add" ? "确认添加" : "确认移除"}
          onCancel={() => setAction(undefined)}
          onConfirm={confirmAction}
        />
      )}
      <Notice message={message} setMessage={setMessage} />
    </>
  );
}

function Login({ onLogin, passkey }: { onLogin: (passkey?: Passkey) => void; passkey?: Passkey }) {
  const [message, setMessage] = useState("");

  return (
    <section className="panel identity-login-card" aria-labelledby="identity-login-title">
      <header className="identity-login-heading">
        <h1 id="identity-login-title">登录工作区</h1>
        <p className="muted">只读资产账本工作区</p>
        <p id="identity-login-demo" className="muted">
          离线模拟。已填入示例账号与密码，点击即可登录。
        </p>
      </header>
      <button
        type="button"
        className="primary"
        onClick={() => {
          if (passkey) onLogin(passkey);
          else setMessage("暂无 Passkey，请使用示例账号密码登录。");
        }}
      >
        使用 Passkey 登录
      </button>
      {message && (
        <p className="negative identity-login-message" role="alert">
          {message}
        </p>
      )}
      <div className="muted identity-login-divider">或使用管理员账号与密码</div>
      <form
        autoComplete="off"
        onSubmit={(event) => {
          event.preventDefault();
          onLogin();
        }}
      >
        <label className="identity-field">
          管理员账号
          <input type="text" value="示例管理员" readOnly aria-describedby="identity-login-demo" />
        </label>
        <label className="identity-field">
          密码
          <input type="password" value="示例密码" readOnly aria-describedby="identity-login-demo" />
        </label>
        <button type="submit">账号密码登录</button>
      </form>
    </section>
  );
}

export function Identity({ page, onReplay, accounts, setAccounts, onSession }: IdentityProps) {
  const [passkeys, setPasskeys] = useState(passkeysInitial);
  const nextPasskeyId = useRef(passkeysInitial.length + 1);
  const [session, setSession] = useState<Session | null>({
    method: `Passkey（${passkeysInitial[0].name}）`,
    startedAt: "2026-12-11 10:12",
  });

  function addPasskey() {
    const id = nextPasskeyId.current++;
    const addedOn = actionTime.format().slice(0, 10);
    setPasskeys((previous) => [
      ...previous,
      { id, name: `示例设备 ${id - passkeysInitial.length}`, addedOn },
    ]);
  }

  function login(passkey?: Passkey) {
    const startedAt = actionTime.format();
    if (passkey) {
      setPasskeys((previous) =>
        previous.map((entry) => (entry.id === passkey.id ? { ...entry, lastUsedAt: startedAt } : entry)),
      );
    }
    setSession({ method: passkey ? `Passkey（${passkey.name}）` : "管理员账号与密码", startedAt });
    onSession(true);
  }

  if (!page) return null;
  return (
    <div className={page === "login" ? "identity identity-login" : "identity"}>
      {page === "accounts" && <Accounts accounts={accounts} setAccounts={setAccounts} onReplay={onReplay} />}
      {page === "security" && (
        <Security
          passkeys={passkeys}
          session={session}
          onAdd={addPasskey}
          onRemove={(id) => setPasskeys((previous) => previous.filter((entry) => entry.id !== id))}
          onLogout={() => {
            setSession(null);
            onSession(false);
          }}
        />
      )}
      {page === "login" && <Login onLogin={login} passkey={passkeys[0]} />}
    </div>
  );
}
