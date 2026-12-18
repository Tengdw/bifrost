import { useId, useLayoutEffect, useRef, useState } from "react";
import { Badge, Button, Panel } from "./components";
import "./login-security.css";

export interface SecurityPasskey {
  id: string;
  name: string;
  addedOn: string;
  lastUsedAt: string | null;
}

interface LoginSecurityPanelProps {
  items: SecurityPasskey[] | null;
  sessionDetails?: { method: string; startedAt: string };
  error?: string;
  pending?: boolean;
  readError?: boolean;
  onRetry?: () => void;
  onAdd?: () => void;
  onRemove: (id: string) => boolean | Promise<boolean>;
  onLogout: () => void;
  loggingOut?: boolean;
}

interface RemovePasskeyDialogProps {
  item: SecurityPasskey;
  pending: boolean;
  error?: string;
  onCancel: () => void;
  onConfirm: () => void;
}

function RemovePasskeyDialog({
  item,
  pending,
  error,
  onCancel,
  onConfirm,
}: RemovePasskeyDialogProps) {
  const dialog = useRef<HTMLDialogElement>(null);
  const titleId = useId();
  const descriptionId = useId();

  useLayoutEffect(() => {
    const element = dialog.current;
    if (!element) return;
    element.showModal();
    return () => element.close();
  }, []);

  return (
    <dialog
      ref={dialog}
      className="bf-security-dialog"
      aria-labelledby={titleId}
      aria-describedby={descriptionId}
      onCancel={(event) => {
        event.preventDefault();
        if (!pending) onCancel();
      }}
    >
      <h2 id={titleId}>移除 Passkey</h2>
      <p id={descriptionId}>
        移除「{item.name}」（添加于 {item.addedOn}）后，该设备将无法再用于
        Passkey 登录。
      </p>
      {error && (
        <p className="bf-security-error" role="alert">
          {error}
        </p>
      )}
      <div className="bf-security-actions">
        <Button disabled={pending} onClick={onCancel}>
          取消
        </Button>
        <Button variant="primary" disabled={pending} onClick={onConfirm}>
          {pending ? "正在移除…" : "确认移除"}
        </Button>
      </div>
    </dialog>
  );
}

export function LoginSecurityPanel({
  items,
  sessionDetails,
  error,
  pending: updating = false,
  loggingOut = false,
  readError = false,
  onRetry,
  onAdd,
  onRemove,
  onLogout,
}: LoginSecurityPanelProps) {
  const titleId = useId();
  const sessionId = useId();
  const pending = updating || loggingOut;
  const list = useRef<HTMLDivElement>(null);
  const [removal, setRemoval] = useState<
    { item: SecurityPasskey; attempted: boolean } | undefined
  >();

  async function confirmRemoval() {
    if (!removal) return;
    setRemoval({ ...removal, attempted: true });
    if (await onRemove(removal.item.id)) {
      setRemoval(undefined);
      // 对话框关闭且该行被移除后，列表仍是可用的焦点目标。
      requestAnimationFrame(() => list.current?.focus({ preventScroll: true }));
    }
  }

  return (
    <div className="bf-security">
      {error && !removal?.attempted && (
        <p className="bf-security-error" role="alert">
          {error}
        </p>
      )}
      <Panel className="bf-security-list" aria-labelledby={titleId}>
        <div className="bf-security-heading">
          <div>
            <h2 id={titleId}>Passkey 管理</h2>
            <p>使用硬件密钥或设备生物识别进行无密码登录。</p>
          </div>
          {onAdd && (
            <Button variant="primary" disabled={pending} onClick={onAdd}>
              添加 Passkey
            </Button>
          )}
        </div>
        {!onAdd && (
          <p className="bf-security-message">
            请在支持 Passkey 的浏览器中添加 Passkey。
          </p>
        )}
        {readError && (
          <div className="bf-security-message bf-security-read-error">
            <p className="bf-security-error" role="alert">
              无法读取已绑定的 Passkey。
            </p>
            <Button onClick={onRetry}>重新读取</Button>
          </div>
        )}
        <div
          ref={list}
          className="bf-security-scroll"
          role="region"
          aria-label="Passkey 列表"
          tabIndex={items?.length ? 0 : -1}
        >
          <table>
            <thead>
              <tr>
                <th scope="col">设备名称</th>
                <th scope="col">添加时间</th>
                <th scope="col">最近使用</th>
                <th scope="col">操作</th>
              </tr>
            </thead>
            <tbody>
              {items?.map((item) => (
                <tr key={item.id}>
                  <td>{item.name}</td>
                  <td>{item.addedOn}</td>
                  <td>{item.lastUsedAt ?? "尚未使用"}</td>
                  <td>
                    <Button
                      variant="link"
                      disabled={pending}
                      onClick={() => setRemoval({ item, attempted: false })}
                    >
                      移除
                    </Button>
                  </td>
                </tr>
              ))}
              {!readError && !items?.length && (
                <tr>
                  <td colSpan={4} className="bf-security-empty">
                    {items === null ? (
                      <span role="status">正在读取 Passkey…</span>
                    ) : (
                      "尚未绑定 Passkey。"
                    )}
                  </td>
                </tr>
              )}
            </tbody>
          </table>
        </div>
      </Panel>
      <Panel className="bf-security-session" aria-labelledby={sessionId}>
        <div>
          <h2 id={sessionId}>当前会话</h2>
          <dl>
            {sessionDetails && (
              <>
                <div>
                  <dt>登录方式</dt>
                  <dd>{sessionDetails.method}</dd>
                </div>
                <div>
                  <dt>登录时间</dt>
                  <dd>北京时间 {sessionDetails.startedAt}</dd>
                </div>
              </>
            )}
            <div>
              <dt>会话状态</dt>
              <dd>
                <Badge tone="positive">有效</Badge>
              </dd>
            </div>
          </dl>
        </div>
        <Button disabled={pending} onClick={onLogout}>
          {loggingOut ? "退出中…" : "退出登录"}
        </Button>
      </Panel>
      {removal && (
        <RemovePasskeyDialog
          item={removal.item}
          pending={pending}
          error={removal.attempted ? error : undefined}
          onCancel={() => setRemoval(undefined)}
          onConfirm={() => void confirmRemoval()}
        />
      )}
    </div>
  );
}
