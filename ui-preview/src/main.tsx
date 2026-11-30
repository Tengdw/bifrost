import { Segmented, Space } from "antd";
import { useState } from "react";
import { createRoot } from "react-dom/client";
import { AmountFormattersContext } from "../../web/src/shared/AmountFormattersContext";
import { createAmountFormatters } from "../../web/src/shared/displayAmount";
import { Dashboard } from "../../web/src/features/dashboard/Dashboard";
import { allAccounts } from "../../web/src/features/dashboard/model";
import type { DashboardSelection } from "../../web/src/features/dashboard/model";
import { accounts, latestDate, minMonth, previewData } from "./data";
import type { PreviewScenario } from "./data";

const previewAmounts = createAmountFormatters({
  cashDigits: { USD: 2 },
  holdingQuotePreference: [],
  markets: { spot: {}, usdm: {} },
});

const scenarios = [
  { value: "complete", label: "完整" },
  { value: "missing-price", label: "缺价" },
  { value: "missing-flows", label: "缺流水" },
] satisfies { value: PreviewScenario; label: string }[];

const scenarioDescriptions: Record<PreviewScenario, string> = {
  complete: "示例外部资金流按日初计入。",
  "missing-price": "主账号 11 月 12 日日终及 16 日最新采集的美股缺价。",
  "missing-flows": "策略账号 11 月 5 日和 16 日的外部资金流水缺失。",
};

function App() {
  const [selection, onSelect] = useState<DashboardSelection>({
    account: allAccounts,
    range: 30,
    month: latestDate.slice(0, 7),
  });
  const [scenario, setScenario] = useState<PreviewScenario>("complete");

  return (
    <AmountFormattersContext.Provider value={previewAmounts}>
      <Dashboard
        preview
        notices={
          <Space className="dashboard-notice" wrap>
            <Segmented<PreviewScenario>
              aria-label="示例场景"
              value={scenario}
              onChange={setScenario}
              options={scenarios}
            />
            <span aria-live="polite">{scenarioDescriptions[scenario]}</span>
          </Space>
        }
        accounts={accounts}
        minMonth={minMonth}
        latestDate={latestDate}
        selection={selection}
        onSelect={onSelect}
        {...previewData(selection, scenario)}
      />
    </AmountFormattersContext.Provider>
  );
}

const root = document.getElementById("root");
if (root) createRoot(root).render(<App />);
