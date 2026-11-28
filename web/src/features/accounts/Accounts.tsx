import { useState } from "react";
import { Alert, Button, Modal } from "antd";
import {
  bindAccount,
  rotateAccount,
  disableAccount,
  renameAccount,
  RequestError,
} from "../../api/snapshots";
import type { Account } from "../../api/snapshots";
function failure(error: unknown) {
  return error instanceof RequestError && error.status === 409
    ? "账号身份冲突：请核对新凭据是否属于同一交易所账号。"
    : "操作失败，请检查只读权限、连接和输入后重试。";
}
export function Accounts({
  items,
  onChange,
  onReplay,
  expandedAccountId,
}: {
  items: Account[];
  onChange: () => void;
  onReplay?: (account: Account, trigger: HTMLElement) => void;
  expandedAccountId?: string;
}) {
  const [target, setTarget] = useState<Account | null | undefined>(undefined);
  const [error, setError] = useState("");
  const [formError, setFormError] = useState("");
  const [busy, setBusy] = useState(false);
  const [modal, confirmHolder] = Modal.useModal();

  function openForm(account: Account | null) {
    setFormError("");
    setTarget(account);
  }

  async function submit(event: React.FormEvent<HTMLFormElement>) {
    event.preventDefault();
    if (busy || target === undefined) return;
    const form = event.currentTarget;
    const data = new FormData(form);
    const credentials = {
      apiKey: String(data.get("apiKey")),
      apiSecret: String(data.get("apiSecret")),
    };
    setBusy(true);
    setFormError("");
    try {
      if (target) await rotateAccount(target.id, credentials);
      else
        await bindAccount({ ...credentials, alias: String(data.get("alias")) });
      form.reset();
      setTarget(undefined);
      onChange();
    } catch (e: unknown) {
      setFormError(failure(e));
    } finally {
      setBusy(false);
    }
  }
  async function disable(account: Account) {
    setBusy(true);
    setError("");
    try {
      await disableAccount(account.id);
      onChange();
    } catch (e: unknown) {
      setError(failure(e));
    } finally {
      setBusy(false);
    }
  }
  async function rename(account: Account, input: HTMLInputElement) {
    const alias = input.value.trim();
    if (!alias || alias === account.alias) {
      input.value = account.alias;
      return;
    }
    input.value = alias;
    setError("");
    try {
      await renameAccount(account.id, alias);
      onChange();
    } catch (e: unknown) {
      if (input.value === alias) input.value = account.alias;
      setError(failure(e));
    }
  }
  return (
    <section className="bf-panel" aria-labelledby="binance-accounts-title">
      <div className="bf-panel-heading">
        <div>
          <h2 id="binance-accounts-title">币安账号</h2>
          {items.length > 0 && (
            <p id="account-alias-help">修改别名后，按 Enter 或移开焦点保存。</p>
          )}
        </div>
        <Button type="primary" onClick={() => openForm(null)}>
          绑定只读账号
        </Button>
      </div>
      {error && <Alert type="error" message={error} />}
      {items.length === 0 ? (
        <p className="bf-list-empty">暂无已绑定账号。</p>
      ) : (
        <ul className="bf-account-list">
          {items.map((account) => (
            <li key={account.id}>
              <div className="bf-account-identity">
                <input
                  aria-label={"别名 " + account.alias}
                  aria-describedby="account-alias-help"
                  defaultValue={account.alias}
                  key={account.alias}
                  maxLength={80}
                  onBlur={(event) => {
                    if (event.currentTarget.value !== account.alias)
                      void rename(account, event.currentTarget);
                  }}
                  onKeyDown={(event) => {
                    if (event.key === "Escape") {
                      event.currentTarget.value = account.alias;
                      event.currentTarget.blur();
                    }
                    if (event.key === "Enter" && !event.nativeEvent.isComposing)
                      event.currentTarget.blur();
                  }}
                />
                <span
                  className="bf-status"
                  data-state={account.disabledAt ? "disabled" : "succeeded"}
                >
                  {account.disabledAt ? "已停用，历史保留" : "已启用"}
                </span>
              </div>
              <div className="bf-actions">
                {onReplay && (
                  <Button
                    aria-expanded={expandedAccountId === account.id}
                    aria-controls={
                      expandedAccountId === account.id
                        ? "account-replay"
                        : undefined
                    }
                    onClick={(event) => onReplay(account, event.currentTarget)}
                  >
                    持仓变动
                  </Button>
                )}
                <Button
                  disabled={busy || !!account.disabledAt}
                  onClick={() => openForm(account)}
                >
                  更换密钥
                </Button>
                <Button
                  type="text"
                  danger
                  disabled={busy || !!account.disabledAt}
                  onClick={() =>
                    modal.confirm({
                      title: "停用 " + account.alias + "？",
                      content: "停止后续刷新，历史仍可查。",
                      okText: "停用",
                      cancelText: "取消",
                      okButtonProps: { danger: true },
                      onOk: () => disable(account),
                    })
                  }
                >
                  停用
                </Button>
              </div>
            </li>
          ))}
        </ul>
      )}
      {confirmHolder}
      <Modal
        className="bf-account-modal"
        open={target !== undefined}
        title={target ? "轮换 " + target.alias + " 的只读凭据" : "绑定只读账号"}
        footer={null}
        onCancel={() => {
          if (!busy) setTarget(undefined);
        }}
        destroyOnHidden
      >
        <form onSubmit={submit} autoComplete="off" className="account-form">
          <p>请输入币安只读 API 凭据。保存后不回显凭据。</p>
          {formError && <Alert type="error" showIcon message={formError} />}
          {!target && (
            <label>
              账号别名
              <input name="alias" required maxLength={80} disabled={busy} />
            </label>
          )}
          <label>
            API Key
            <input
              name="apiKey"
              type="password"
              required
              autoComplete="off"
              disabled={busy}
            />
          </label>
          <label>
            API Secret
            <input
              name="apiSecret"
              type="password"
              required
              autoComplete="new-password"
              disabled={busy}
            />
          </label>
          <Button type="primary" htmlType="submit" loading={busy}>
            验证并保存
          </Button>
        </form>
      </Modal>
    </section>
  );
}
