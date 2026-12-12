import { useEffect, useId, useRef, useState } from "react";
import type { Dispatch, FormEvent, ReactNode, SetStateAction } from "react";
import "./identity.css";
import { LoginPanel } from "../../web/src/shared/ui/LoginPanel";
import { LoginSecurityPanel } from "../../web/src/shared/ui/LoginSecurityPanel";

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
  onRemove: (id: string) => void;
  onLogout: () => void;
}

function Security({ passkeys, session, onAdd, onRemove, onLogout }: SecurityProps) {
  const [adding, setAdding] = useState(false);
  const [message, setMessage] = useState("");

  return (
    <>
      <h1 className="identity-heading">登录安全</h1>
      <LoginSecurityPanel
        items={passkeys.map((item) => ({
          id: String(item.id),
          name: item.name,
          addedOn: item.addedOn,
          lastUsedAt: item.lastUsedAt ?? null,
        }))}
        sessionDetails={session ?? undefined}
        onAdd={() => setAdding(true)}
        onRemove={(id) => {
          const passkey = passkeys.find((item) => String(item.id) === id);
          if (!passkey) return false;
          onRemove(id);
          setMessage(`已移除「${passkey.name}」`);
          return true;
        }}
        onLogout={onLogout}
      />
      {adding && (
        <ConfirmDialog
          title="添加 Passkey"
          description="添加一个预设的演示设备，体验 Passkey 登录。"
          actionLabel="确认添加"
          onCancel={() => setAdding(false)}
          onConfirm={(event) => {
            event.preventDefault();
            onAdd();
            setMessage("已添加演示 Passkey");
            setAdding(false);
          }}
        />
      )}
      <Notice message={message} setMessage={setMessage} />
    </>
  );
}

function Login({ onLogin, passkey }: { onLogin: (passkey?: Passkey) => void; passkey?: Passkey }) {
  const [message, setMessage] = useState("");

  return (
    <LoginPanel
      note="离线模拟。已填入示例账号与密码，点击即可登录。"
      error={message}
      onPasskey={() => {
        if (passkey) onLogin(passkey);
        else setMessage("暂无 Passkey，请使用示例账号密码登录。");
      }}
      password={{
        usernameLabel: "管理员账号",
        submitLabel: "账号密码登录",
        readOnlyValues: { username: "示例管理员", password: "示例密码" },
        onSubmit: (event) => {
          event.preventDefault();
          onLogin();
        },
      }}
    />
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
  if (page === "login") return <Login onLogin={login} passkey={passkeys[0]} />;
  return (
    <div className="identity">
      {page === "accounts" && <Accounts accounts={accounts} setAccounts={setAccounts} onReplay={onReplay} />}
      {page === "security" && (
        <Security
          passkeys={passkeys}
          session={session}
          onAdd={addPasskey}
          onRemove={(id) => setPasskeys((previous) => previous.filter((entry) => String(entry.id) !== id))}
          onLogout={() => {
            setSession(null);
            onSession(false);
          }}
        />
      )}
    </div>
  );
}
