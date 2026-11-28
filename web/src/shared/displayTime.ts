const utcPlusEight = new Intl.DateTimeFormat("sv-SE", {
  timeZone: "Etc/GMT-8", // IANA 固定时区的符号与 UTC 偏移相反。
  year: "numeric",
  month: "2-digit",
  day: "2-digit",
  hour: "2-digit",
  minute: "2-digit",
  second: "2-digit",
  hourCycle: "h23",
});

export function displayTime(value: string | null | undefined) {
  if (!value || !/(?:Z|[+-]\d{2}:\d{2})$/i.test(value)) return "—";
  const instant = Date.parse(value);
  return Number.isFinite(instant) ? utcPlusEight.format(instant) : "—";
}
