import { shiftDate } from "../dashboard/model";

function isCalendarDate(date: string) {
  if (!/^\d{4}-\d{2}-\d{2}$/.test(date)) return false;
  const utc = new Date(date + "T00:00:00Z");
  return (
    Number.isFinite(utc.getTime()) && utc.toISOString().slice(0, 10) === date
  );
}

export function validateReplayDates(from: string, to: string, today: string) {
  if (!isCalendarDate(from) || !isCalendarDate(to))
    return "请选择有效的起止日期。";
  if (from > to) return "结束日期须在开始日期当天或之后。";
  if (to > today) return "结束日期须在 " + today + " 当天或之前。";
  if (to > shiftDate(from, 89)) return "按北京时间最多查询连续 90 天。";
  return "";
}

export function replayInterval(from: string, to: string, today: string) {
  if (validateReplayDates(from, to, today)) return null;
  return {
    from: from + "T00:00:00+08:00",
    to:
      to === today
        ? new Date().toISOString()
        : shiftDate(to, 1) + "T00:00:00+08:00",
  };
}
