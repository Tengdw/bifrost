import { useState } from "react";
import { Select } from "antd";
import { Button } from "../../shared/ui/components";
import { accountOptions, selectedAccountIds } from "./model";
import type { AccountOption, AccountSelection } from "./model";
import { OverviewDialog } from "./OverviewDialog";
import "./overview.css";

const customRange = "custom-range";

export function AccountRange({
  accounts,
  account,
  onChange,
}: {
  accounts: AccountOption[];
  account: AccountSelection;
  onChange: (value: AccountSelection) => void;
}) {
  const [draft, setDraft] = useState<string[] | null>(null);

  return (
    <>
      <Select
        menuItemSelectedIcon="✓"
        className="bf-overview-select"
        aria-label="账户范围"
        value={Array.isArray(account) ? customRange : account}
        labelRender={({ label }) =>
          Array.isArray(account) ? `已选 ${account.length} 个账号` : label
        }
        onChange={onChange}
        options={accountOptions(accounts)}
      />
      {accounts.length > 1 && (
        <Button
          aria-haspopup="dialog"
          onClick={() => setDraft(selectedAccountIds(account, accounts))}
        >
          多选账号
        </Button>
      )}
      {draft && (
        <OverviewDialog title="多选账号" onClose={() => setDraft(null)}>
          <form
            className="bf-overview-account-picker"
            onSubmit={(event) => {
              event.preventDefault();
              const selected = accounts
                .filter(({ id }) => draft.includes(id))
                .map(({ id }) => id);
              if (selected.length === 0) return;
              event.currentTarget.closest("dialog")?.close();
              setDraft(null);
              onChange(selected.length === 1 ? selected[0] : selected);
            }}
          >
            {accounts.map(({ id, name }) => (
              <label key={id}>
                <input
                  type="checkbox"
                  checked={draft.includes(id)}
                  onChange={({ currentTarget }) =>
                    setDraft(
                      currentTarget.checked
                        ? [...draft, id]
                        : draft.filter((value) => value !== id),
                    )
                  }
                />
                {name}
              </label>
            ))}
            <Button
              type="submit"
              variant="primary"
              disabled={draft.length === 0}
            >
              应用
            </Button>
          </form>
        </OverviewDialog>
      )}
    </>
  );
}
