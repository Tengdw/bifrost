import type { ThemeConfig } from "antd";
import palette from "./ledger.module.css";
import { chartColors } from "./shared/ui/chartColors";

export const ledgerColors = {
  primary: palette.primary,
  ink: palette.ink,
  muted: palette.muted,
  border: palette.border,
  paper: palette.paper,
  surface: palette.surface,
  positive: palette.positive,
  negative: palette.negative,
  gold: palette.gold,
  tones: chartColors,
};

export const bifrostTheme: ThemeConfig = {
  components: {
    Select: {
      controlHeight: 36,
      borderRadius: 7,
      fontSize: 13,
      colorBorder: "#d4d4d8",
      hoverBorderColor: "#87a6f0",
      optionHeight: 36,
      optionFontSize: 13,
      optionPadding: "6px 10px",
    },
  },
  token: {
    colorPrimary: palette.primary,
    colorText: palette.ink,
    colorTextSecondary: palette.muted,
    colorBorder: palette.border,
    colorBgContainer: palette.surface,
    colorSuccess: palette.positive,
    colorError: palette.negative,
    colorWarning: palette.gold,
    borderRadius: 8,
    fontFamily:
      '-apple-system,BlinkMacSystemFont,"PingFang SC","Microsoft YaHei",sans-serif',
  },
};
