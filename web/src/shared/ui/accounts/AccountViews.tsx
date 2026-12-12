import { useId, useLayoutEffect, useRef } from "react";
import type { FormEventHandler, MouseEventHandler, ReactNode } from "react";
import { Badge, Button, Panel } from "../components";
import "./accounts.css";

export function AccountToolbar({
  title,
  canBind,
  onBind,
}: {
  title?: string;
  canBind: boolean;
  onBind: () => void;
}) {
  return (
    <div className="bf-accounts-toolbar">
      {title && <h1>{title}</h1>}
      <Button variant="primary" disabled={!canBind} onClick={onBind}>
        绑定只读账号
      </Button>
    </div>
  );
}

export function AccountReplayLink({
  href,
  onClick,
  restoreFocus = false,
  children = "持仓变动",
}: {
  href: string;
  onClick?: MouseEventHandler<HTMLAnchorElement>;
  restoreFocus?: boolean;
  children?: ReactNode;
}) {
  const link = useRef<HTMLAnchorElement>(null);
  useLayoutEffect(() => {
    const element = link.current;
    const active = document.activeElement;
    if (
      restoreFocus &&
      element &&
      (active === document.body || active === element.closest("main"))
    ) {
      element.focus();
    }
  }, [restoreFocus]);

  return (
    <a
      ref={link}
      className="bf-ui-button bf-account-replay-link"
      data-variant="link"
      href={href}
      onClick={onClick}
    >
      {children}
    </a>
  );
}

export interface AccountRow {
  id: string | number;
  alias: ReactNode;
  exchange: string;
  enabled: boolean;
  scopes: string;
  actions: ReactNode;
}

export function AccountList({
  description,
  rows,
  feedback,
}: {
  description: ReactNode;
  rows?: AccountRow[];
  feedback?: ReactNode;
}) {
  const titleId = useId();
  return (
    <Panel className="bf-accounts-list" aria-labelledby={titleId}>
      <div className="bf-accounts-list-heading">
        <h2 id={titleId}>交易所账号</h2>
        <p>{description}</p>
      </div>
      {feedback && <div className="bf-accounts-feedback">{feedback}</div>}
      {rows?.length === 0 && (
        <p className="bf-accounts-empty">暂无已绑定账号。</p>
      )}
      {rows && rows.length > 0 && (
        <div
          className="bf-accounts-scroll"
          role="region"
          aria-label="交易所账号列表"
          tabIndex={0}
        >
          <div className="bf-accounts-columns" aria-hidden="true">
            <span>别名</span>
            <span>交易所</span>
            <span>启用状态</span>
            <span>采集范围</span>
            <span>操作</span>
          </div>
          <ul className="bf-accounts-rows" role="list">
            {rows.map((row) => (
              <li key={row.id} className="bf-accounts-row">
                <div className="bf-accounts-alias">{row.alias}</div>
                <span>{row.exchange}</span>
                <span>
                  <Badge tone={row.enabled ? "positive" : "neutral"}>
                    {row.enabled ? "已启用" : "已停用"}
                  </Badge>
                </span>
                <span className="bf-accounts-muted">{row.scopes || "—"}</span>
                <div className="bf-accounts-actions">{row.actions}</div>
              </li>
            ))}
          </ul>
        </div>
      )}
    </Panel>
  );
}

export function AccountDialog({
  title,
  description,
  actionLabel,
  busy = false,
  error,
  children,
  onCancel,
  onSubmit,
}: {
  title: string;
  description: string;
  actionLabel: string;
  busy?: boolean;
  error?: string;
  children?: ReactNode;
  onCancel: () => void;
  onSubmit: FormEventHandler<HTMLFormElement>;
}) {
  const dialog = useRef<HTMLDialogElement>(null);
  const titleId = useId();
  const descriptionId = useId();

  useLayoutEffect(() => {
    const element = dialog.current;
    if (!element) return;
    const trigger = document.activeElement;
    element.showModal();
    return () => {
      element.close();
      if (trigger instanceof HTMLElement && trigger.isConnected)
        trigger.focus();
    };
  }, []);

  return (
    <dialog
      ref={dialog}
      className="bf-accounts-dialog"
      role="dialog"
      aria-labelledby={titleId}
      aria-describedby={descriptionId}
      onCancel={(event) => {
        event.preventDefault();
        if (!busy) onCancel();
      }}
    >
      <form onSubmit={onSubmit} autoComplete="off" aria-busy={busy}>
        <h2 id={titleId}>{title}</h2>
        <p id={descriptionId}>{description}</p>
        {children && <div className="bf-accounts-fields">{children}</div>}
        {error && <p role="alert">{error}</p>}
        <div className="bf-accounts-dialog-actions">
          <Button onClick={onCancel} disabled={busy}>
            取消
          </Button>
          <Button type="submit" variant="primary" disabled={busy}>
            {busy ? "处理中…" : actionLabel}
          </Button>
        </div>
      </form>
    </dialog>
  );
}
