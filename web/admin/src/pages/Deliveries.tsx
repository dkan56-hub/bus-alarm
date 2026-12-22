import { useLoad, type Delivery } from "../api";
import { clock, day, seconds } from "../format";
import { Failed, Header, Pill } from "../ui";

export function result(d: Delivery) {
  if (d.result === "blocked") return <Pill tone="bad">403 차단</Pill>;
  if (d.attempts > 1) return <Pill tone="warn">재시도 {d.attempts - 1}회 후 성공</Pill>;
  return <Pill tone="ok">성공</Pill>;
}

export default function Deliveries() {
  const { data, error, reload } = useLoad<Delivery[]>("/deliveries?limit=100");
  return (
    <section aria-labelledby="page-title">
      <Header title="발송 기록" desc="보낸 알림과 지연(최근 100건). 지연 = 기준 충족을 처음 본 시각 → 텔레그램 응답 시각.">
        <button className="btn" type="button" onClick={reload}>
          새로고침
        </button>
      </Header>
      <Failed error={error} />
      <div className="card">
        <table>
          <caption className="sr-only">발송 기록</caption>
          <thead>
            <tr>
              <th scope="col">시각</th>
              <th scope="col">예약</th>
              <th scope="col">정류소</th>
              <th scope="col">버스·차량</th>
              <th scope="col">남은 정류장</th>
              <th scope="col">지연</th>
              <th scope="col">결과</th>
            </tr>
          </thead>
          <tbody>
            {data?.map((d) => (
              <tr key={d.id}>
                <td>
                  <span className="sub">{day(d.sentAt)}</span> {clock(d.sentAt)}
                </td>
                <td>#{d.reservationId}</td>
                <td>{d.stopName}</td>
                <td>
                  {d.routeNo} · {d.vehicleId}
                </td>
                <td>{d.remainingStops ?? "–"}</td>
                <td>{d.delayMs === null ? "–" : seconds(d.delayMs)}</td>
                <td>{result(d)}</td>
              </tr>
            ))}
            {data?.length === 0 && (
              <tr>
                <td colSpan={7} className="empty">
                  아직 보낸 알림이 없습니다.
                </td>
              </tr>
            )}
          </tbody>
        </table>
      </div>
    </section>
  );
}
