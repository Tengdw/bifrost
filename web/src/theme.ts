import type { ThemeConfig } from "antd";
import palette from "./ledger.module.css";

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
  tones: [palette.primary, "#c39951", "#7ca391", "#acb8ae"],
};

export const bifrostTheme: ThemeConfig = {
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
