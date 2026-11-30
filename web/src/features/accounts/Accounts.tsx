import { useState } from "react";
import { Alert, Button, Modal, Select } from "antd";
import {
  bindAccount,
  rotateAccount,
  disableAccount,
  renameAccount,
  RequestError,
  okxRegions,
} from "../../api/snapshots";
import type { Account, AccountProvider, OkxRegion } from "../../api/snapshots";
import { scopeLabel } from "../../shared/accountScopes";

const credentialLabels = {
  apiKey: "API Key",
  apiSecret: "API Secret",
  passphrase: "Passphrase",
};
const regionLabels: Record<OkxRegion, string> = {
  global: "Global",
  us: "US",
  eu: "EU",
};
function failure(error: unknown) {
  return error instanceof RequestError && error.status === 409
    ? "账号身份冲突：请核对新凭据是否属于同一交易所账号。"
    : "操作失败，请检查只读权限、连接和输入后重试。";
}
export function Accounts({
  items,
  providers,
  onChange,
  onReplay,
  expandedAccountId,
}: {
  items: Account[];
  providers: AccountProvider[];
  onChange: () => void;
  onReplay?: (account: Account, trigger: HTMLElement) => void;
  expandedAccountId?: string;
}) {
  const [target, setTarget] = useState<Account | null | undefined>(undefined);
  const [providerId, setProviderId] = useState<string>();
  const [region, setRegion] = useState<OkxRegion | "inherit">("global");
  const [error, setError] = useState("");
  const [formError, setFormError] = useState("");
  const [busy, setBusy] = useState(false);
  const [modal, confirmHolder] = Modal.useModal();
  const provider = providers.find(
    (entry) => entry.provider === (target?.provider ?? providerId),
  );

  function openForm(account: Account | null) {
    setFormError("");
    setProviderId(account?.provider ?? providers[0]?.provider);
    setRegion(account ? "inherit" : "global");
    setTarget(account);
  }

  async function submit(event: React.FormEvent<HTMLFormElement>) {
    event.preventDefault();
    if (busy || target === undefined || !provider) return;
    const form = event.currentTarget;
    const data = new FormData(form);
    const credentials = {
      apiKey: String(data.get("apiKey")),
      apiSecret: String(data.get("apiSecret")),
      ...(provider.credentialFields.includes("passphrase")
        ? { passphrase: String(data.get("passphrase")) }
        : {}),
      ...(provider.credentialFields.includes("region") && region !== "inherit"
        ? { region }
        : {}),
    };
    setBusy(true);
    setFormError("");
    try {
      if (target) await rotateAccount(target.id, credentials);
      else
        await bindAccount({
          ...credentials,
          alias: String(data.get("alias")),
          provider: provider.provider,
        });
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
    <section className="bf-panel" aria-labelledby="exchange-accounts-title">
      <div className="bf-panel-heading">
        <div>
          <h2 id="exchange-accounts-title">交易所账号</h2>
          {items.length > 0 && (
            <p id="account-alias-help">修改别名后，按 Enter 或移开焦点保存。</p>
          )}
        </div>
        <Button
          type="primary"
          disabled={providers.length === 0}
          onClick={() => openForm(null)}
        >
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
                <span>{account.providerName}</span>
                <span
                  className="bf-status"
                  data-state={account.disabledAt ? "disabled" : "succeeded"}
                >
                  {account.disabledAt ? "已停用，历史保留" : "已启用"}
                </span>
              </div>
              <div className="bf-actions">
                {onReplay && account.features.tradeReplay && (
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
                  disabled={
                    busy ||
                    !!account.disabledAt ||
                    !providers.some(
                      ({ provider }) => provider === account.provider,
                    )
                  }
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
          <p>请输入{provider?.displayName}只读 API 凭据。保存后不回显凭据。</p>
          {provider && provider.wallets.length > 0 && (
            <p>采集范围 {provider.wallets.map(scopeLabel).join("、")}</p>
          )}
          {formError && <Alert type="error" showIcon message={formError} />}
          {!target && (
            <>
              <label>
                交易所
                <Select
                  aria-label="交易所"
                  value={providerId}
                  options={providers.map(({ provider, displayName }) => ({
                    value: provider,
                    label: displayName,
                  }))}
                  disabled={busy}
                  onChange={(next) => {
                    setProviderId(next);
                    setRegion("global");
                    setFormError("");
                  }}
                />
              </label>
              <label>
                账号别名
                <input name="alias" required maxLength={80} disabled={busy} />
              </label>
            </>
          )}
          {provider?.credentialFields.map((field) =>
            field === "region" ? (
              <label key={field}>
                API 地区
                <select
                  value={region}
                  onChange={(event) => {
                    const value = event.currentTarget.value;
                    const nextRegion = okxRegions.find(
                      (entry) => entry === value,
                    );
                    setRegion(nextRegion ?? "inherit");
                  }}
                  disabled={busy}
                >
                  {target && <option value="inherit">沿用原地区</option>}
                  {okxRegions.map((value) => (
                    <option key={value} value={value}>
                      {regionLabels[value]}
                    </option>
                  ))}
                </select>
              </label>
            ) : (
              <label key={provider.provider + "/" + field}>
                {credentialLabels[field]}
                <input
                  name={field}
                  type="password"
                  required
                  autoComplete={field === "apiKey" ? "off" : "new-password"}
                  disabled={busy}
                />
              </label>
            ),
          )}
          <Button
            type="primary"
            htmlType="submit"
            loading={busy}
            disabled={!provider}
          >
            验证并保存
          </Button>
        </form>
      </Modal>
    </section>
  );
}
