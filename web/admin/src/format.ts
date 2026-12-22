// 화면 표시용 형식. 시각은 서울 기준.
const num = new Intl.NumberFormat("ko-KR");
export const n = (v: number) => num.format(v);

export const seconds = (ms: number) => (ms < 1000 ? `${Math.round(ms)}ms` : (ms / 1000).toFixed(1) + "s");

const time = new Intl.DateTimeFormat("ko-KR", {
  timeZone: "Asia/Seoul",
  hour: "2-digit",
  minute: "2-digit",
  second: "2-digit",
  hour12: false,
});
const date = new Intl.DateTimeFormat("ko-KR", { timeZone: "Asia/Seoul", month: "2-digit", day: "2-digit" });
export const clock = (iso: string | Date) => time.format(new Date(iso));
export const day = (iso: string) => date.format(new Date(iso));

const DAY = ["일", "월", "화", "수", "목", "금", "토"];

// weekdays는 0=일 … 6=토.
export function weekdays(days: number[]): string {
  const s = [...days].sort().join("");
  if (s === "0123456") return "매일";
  if (s === "12345") return "평일";
  if (s === "06") return "주말";
  return [...days].sort().map((d) => DAY[d]).join("·");
}

export const percent = (part: number, whole: number) => (whole > 0 ? Math.round((part / whole) * 100) : 0);
