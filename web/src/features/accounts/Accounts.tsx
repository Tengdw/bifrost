import type { ReactNode } from "react";
import { useId, useRef, useState } from "react";
import { Select } from "antd";
import {
  bindAccount,
  rotateAccount,
  disableAccount,
  renameAccount,
  RequestError,
  okxRegions,
} from "../../api/snapshots";
import type { Account, AccountProvider, OkxRegion } from "../../api/snapshots";
import {
  AccountDialog,
  AccountList,
  AccountReplayLink,
  AccountToolbar,
} from "../../shared/ui/accounts/AccountViews";
import { Button } from "../../shared/ui/components";
import {
  accountReplayOrigin,
  followAccountReplayLink,
} from "../replay/accountReplayNavigation";
import { scopeLabel } from "../../shared/accountScopes";

const credentialLabels = {
  apiKey: "API Key",
  apiSecret: "API Secret",
  passphrase: "Passphrase",
};
const scopeSummaryLabels: Readonly<Record<string, string>> = {
  usdm: "合约",
  trading: "交易",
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
type AccountAction =
  | { kind: "bind" }
  | { kind: "rotate"; account: Account }
  | { kind: "disable"; account: Account; focusAfter: HTMLInputElement | null };

export function Accounts({
  items,
  feedback,
  providers,
  onChange,
  onUnauthorized,
  replayAvailable,
}: {
  items?: Account[];
  feedback?: ReactNode;
  providers: AccountProvider[];
  onChange: (account: Account) => void;
  onUnauthorized: () => void;
  replayAvailable: boolean;
}) {
  const [action, setAction] = useState<AccountAction>();
  const [providerId, setProviderId] = useState<string>();
  const [region, setRegion] = useState<OkxRegion | "inherit">("global");
  const [error, setError] = useState("");
  const [formError, setFormError] = useState("");
  const [busy, setBusy] = useState(false);
  const providerSelectId = useId();
  const submitting = useRef(false);
  const renaming = useRef(new Set<string>());
  const replayOrigin = accountReplayOrigin();
  const target = action && action.kind !== "bind" ? action.account : undefined;
  const provider = providers.find(
    (entry) => entry.provider === (target?.provider ?? providerId),
  );

  function openForm(account: Account | null) {
    setFormError("");
    setProviderId(account?.provider ?? providers[0]?.provider);
    setRegion(account ? "inherit" : "global");
    setAction(account ? { kind: "rotate", account } : { kind: "bind" });
  }

  function closeForm() {
    if (!submitting.current) setAction(undefined);
  }

  async function submit(event: React.FormEvent<HTMLFormElement>) {
    event.preventDefault();
    if (submitting.current || !action) return;
    submitting.current = true;
    setBusy(true);
    setFormError("");
    const form = event.currentTarget;
    try {
      if (action.kind === "disable") {
        const saved = await disableAccount(action.account.id);
        setAction(undefined);
        onChange(saved);
        requestAnimationFrame(() => action.focusAfter?.focus());
        return;
      }
      if (!provider) return;
      const data = new FormData(form);
      const credentials = {
        apiKey: String(data.get("apiKey") ?? ""),
        apiSecret: String(data.get("apiSecret") ?? ""),
        ...(provider.credentialFields.includes("passphrase")
          ? { passphrase: String(data.get("passphrase") ?? "") }
          : {}),
        ...(provider.credentialFields.includes("region") && region !== "inherit"
          ? { region }
          : {}),
      };
      const saved =
        action.kind === "rotate"
          ? await rotateAccount(action.account.id, credentials)
          : await bindAccount({
              ...credentials,
              alias: String(data.get("alias") ?? ""),
              provider: provider.provider,
            });
      form.reset();
      setAction(undefined);
      onChange(saved);
    } catch (error: unknown) {
      if (error instanceof RequestError && error.status === 401)
        onUnauthorized();
      else setFormError(failure(error));
    } finally {
      submitting.current = false;
      setBusy(false);
    }
  }

  async function rename(account: Account, input: HTMLInputElement) {
    if (renaming.current.has(account.id)) return;
    const alias = input.value.trim();
    if (!alias || alias === account.alias) {
      input.value = account.alias;
      return;
    }
    input.value = alias;
    input.readOnly = true;
    renaming.current.add(account.id);
    setError("");
    try {
      onChange(await renameAccount(account.id, alias));
    } catch (e: unknown) {
      if (input.value === alias) input.value = account.alias;
      if (e instanceof RequestError && e.status === 401) onUnauthorized();
      else setError(failure(e));
    } finally {
      input.readOnly = false;
      renaming.current.delete(account.id);
    }
  }
  return (
    <>
      <AccountToolbar
        canBind={providers.length > 0}
        onBind={() => openForm(null)}
      />
      <AccountList
        description={
          <>
            仅用于只读资产采集，停用账号将保留历史快照与核对记录。
            {items && items.length > 0 && (
              <span id="account-alias-help">
                修改别名后，按 Enter 或移开焦点保存。
              </span>
            )}
          </>
        }
        feedback={
          (feedback || error) && (
            <>
              {feedback}
              {error && <p role="alert">{error}</p>}
            </>
          )
        }
        rows={items?.map((account) => ({
          id: account.id,
          exchange: account.providerName,
          scopes: account.wallets
            .map((scope) => scopeSummaryLabels[scope] ?? scopeLabel(scope))
            .join("、"),
          enabled: !account.disabledAt,
          alias: (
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
          ),
          actions: (
            <>
              {replayAvailable && account.features.tradeReplay && (
                <AccountReplayLink
                  href={
                    "/latest?" +
                    new URLSearchParams({
                      tab: "replay",
                      accountId: account.id,
                    })
                  }
                  restoreFocus={replayOrigin === account.id}
                  onClick={(event) =>
                    followAccountReplayLink(event, account.id)
                  }
                />
              )}
              {!account.disabledAt && (
                <>
                  <Button
                    variant="link"
                    aria-label="轮换凭据（更换密钥）"
                    disabled={
                      busy ||
                      !providers.some(
                        ({ provider }) => provider === account.provider,
                      )
                    }
                    onClick={() => openForm(account)}
                  >
                    轮换凭据
                  </Button>
                  <Button
                    variant="link"
                    className="bf-accounts-muted"
                    disabled={busy}
                    onClick={(event) => {
                      setFormError("");
                      setAction({
                        kind: "disable",
                        account,
                        focusAfter:
                          event.currentTarget
                            .closest("li")
                            ?.querySelector("input") ?? null,
                      });
                    }}
                  >
                    停用
                  </Button>
                </>
              )}
              {account.disabledAt &&
                !(replayAvailable && account.features.tradeReplay) && (
                  <span className="bf-accounts-muted">—</span>
                )}
            </>
          ),
        }))}
      />
      {action?.kind === "disable" ? (
        <AccountDialog
          title="停用账号"
          description={`停用「${action.account.alias}」后将停止采集，历史快照与核对记录可以继续查看。`}
          actionLabel="确认停用"
          busy={busy}
          error={formError}
          onCancel={closeForm}
          onSubmit={submit}
        />
      ) : action && provider ? (
        <AccountDialog
          title={
            target ? "轮换 " + target.alias + " 的只读凭据" : "绑定只读账号"
          }
          description={`请输入${provider.displayName}只读 API 凭据。保存后不回显凭据。`}
          actionLabel="验证并保存"
          busy={busy}
          error={formError}
          onCancel={closeForm}
          onSubmit={submit}
        >
          {provider.wallets.length > 0 && (
            <p>采集范围 {provider.wallets.map(scopeLabel).join("、")}</p>
          )}
          {!target && (
            <>
              <div className="bf-accounts-provider-field">
                <label htmlFor={providerSelectId}>交易所</label>
                <Select
                  menuItemSelectedIcon="✓"
                  id={providerSelectId}
                  aria-label="交易所"
                  value={providerId}
                  options={providers.map(({ provider, displayName }) => ({
                    value: provider,
                    label: displayName,
                  }))}
                  disabled={busy}
                  virtual={false}
                  getPopupContainer={(element) =>
                    element.closest("dialog") ?? element
                  }
                  onChange={(next) => {
                    setProviderId(next);
                    setRegion("global");
                    setFormError("");
                  }}
                />
              </div>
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
        </AccountDialog>
      ) : null}
    </>
  );
}
