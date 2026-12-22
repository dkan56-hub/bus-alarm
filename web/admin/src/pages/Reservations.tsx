import { useState } from "react";
import { post, useLoad, type Reservation, type ReservationPage, type Status } from "../api";
import { n, weekdays } from "../format";
import { Confirm, Failed, Header, Pill, type Tone } from "../ui";

export const STATUS: Record<Status, [string, Tone]> = {
  on: ["켜짐", "ok"],
  paused_today: ["오늘 쉬기", "warn"],
  off: ["꺼짐", "warn"],
  blocked: ["차단으로 중지", "bad"],
};

export default function Reservations() {
  const [q, setQ] = useState("");
  const [query, setQuery] = useState("");
  const [status, setStatus] = useState("");
  const [page, setPage] = useState(1);
  const params = new URLSearchParams({ q: query, status, page: String(page) });
  const { data, error, reload } = useLoad<ReservationPage>("/reservations?" + params);
  const [target, setTarget] = useState<Reservation>();
  const [busy, setBusy] = useState(false);
  const [actionError, setActionError] = useState<string>();

  const turnOn = target?.status === "off" || target?.status === "blocked";
  const run = async () => {
    if (!target) return;
    setBusy(true);
    try {
      await post(`/reservations/${target.id}/active`, { active: turnOn });
      setTarget(undefined);
      reload();
    } catch (e) {
      setActionError((e as Error).message);
    } finally {
      setBusy(false);
    }
  };

  const from = data && data.total ? (data.page - 1) * data.pageSize + 1 : 0;
  const to = data ? Math.min(data.page * data.pageSize, data.total) : 0;
  return (
    <section aria-labelledby="page-title">
      <Header title="예약" desc="사용자 예약을 찾아보고 필요하면 끄기. 수정은 사용자가 텔레그램에서." />
      <form
        className="filters"
        role="search"
        onSubmit={(e) => {
          e.preventDefault();
          setPage(1);
          setQuery(q.trim());
        }}
      >
        <label className="sr-only" htmlFor="res-q">
          검색
        </label>
        <input
          id="res-q"
          type="search"
          value={q}
          onChange={(e) => setQ(e.target.value)}
          placeholder="정류소·버스·chat id 끝자리 검색"
        />
        <label className="sr-only" htmlFor="res-status">
          상태
        </label>
        <select
          id="res-status"
          value={status}
          onChange={(e) => {
            setPage(1);
            setStatus(e.target.value);
          }}
        >
          <option value="">전체 상태</option>
          {Object.entries(STATUS).map(([k, [label]]) => (
            <option key={k} value={k}>
              {label}
            </option>
          ))}
        </select>
        <button className="btn" type="submit">
          검색
        </button>
      </form>
      <Failed error={error} />
      <div className="card">
        <table>
          <caption className="sr-only">예약 목록</caption>
          <thead>
            <tr>
              <th scope="col">#</th>
              <th scope="col">사용자</th>
              <th scope="col">정류소</th>
              <th scope="col">버스</th>
              <th scope="col">요일·시간대</th>
              <th scope="col">기준</th>
              <th scope="col">상태</th>
              <th scope="col">오늘 알림</th>
              <th scope="col">
                <span className="sr-only">동작</span>
              </th>
            </tr>
          </thead>
          <tbody>
            {data?.items.map((r) => {
              const [label, tone] = STATUS[r.status];
              const on = r.status === "on" || r.status === "paused_today";
              return (
                <tr key={r.id}>
                  <td>{r.id}</td>
                  <td>…{r.chatTail}</td>
                  <td>
                    {r.stopName} <span className="sub">({r.stopId})</span>
                  </td>
                  <td>{r.routeNo}</td>
                  <td>
                    {weekdays(r.weekdays)} {r.start}–{r.end}
                  </td>
                  <td>{r.stopsBefore}정거장</td>
                  <td>
                    <Pill tone={tone}>{label}</Pill>
                  </td>
                  <td>{on ? `${r.sentToday} / ${r.maxPerDay}` : "–"}</td>
                  <td>
                    <button
                      className="btn"
                      type="button"
                      onClick={() => {
                        setActionError(undefined);
                        setTarget(r);
                      }}
                      aria-label={`예약 ${r.id} ${on ? "끄기" : "켜기"}`}
                    >
                      {on ? "끄기" : "켜기"}
                    </button>
                  </td>
                </tr>
              );
            })}
            {data?.items.length === 0 && (
              <tr>
                <td colSpan={9} className="empty">
                  조건에 맞는 예약이 없습니다.
                </td>
              </tr>
            )}
          </tbody>
        </table>
        {data && (
          <nav className="pager" aria-label="페이지">
            <span>
              {n(from)}–{n(to)} / {n(data.total)}건
            </span>
            <button className="btn" type="button" disabled={page <= 1} onClick={() => setPage(page - 1)}>
              이전
            </button>
            <button className="btn" type="button" disabled={to >= data.total} onClick={() => setPage(page + 1)}>
              다음
            </button>
          </nav>
        )}
      </div>
      <Confirm
        open={!!target}
        title={turnOn ? "예약을 켤까요?" : "예약을 끌까요?"}
        confirmLabel={turnOn ? "켜기" : "끄기"}
        busy={busy}
        error={actionError}
        onConfirm={run}
        onCancel={() => setTarget(undefined)}
      >
        {target && (
          <p>
            #{target.id} · {target.stopName} {target.routeNo}번 · {weekdays(target.weekdays)} {target.start}–
            {target.end}
            <br />
            {turnOn
              ? "다시 알림을 보냅니다."
              : "사용자가 텔레그램에서 /on 하거나 여기서 켤 때까지 알림을 보내지 않습니다."}{" "}
            실행 기록에 남습니다.
          </p>
        )}
      </Confirm>
    </section>
  );
}
