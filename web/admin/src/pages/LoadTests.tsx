import { useLoad, type LoadTestRun } from "../api";
import { day, n, seconds } from "../format";
import { Failed, Header, Pill } from "../ui";

const TARGET_MS = 5000;

export default function LoadTests() {
  const { data, error } = useLoad<LoadTestRun[]>("/loadtests");
  return (
    <section aria-labelledby="page-title">
      <Header
        title="부하 테스트"
        desc="k6로 스테이징에 돌린 회차별 결과. 목표: 예약 10만 · 정류소 2,000곳 · 피크 1시간 · 발송 지연 95% 5초 이내."
      />
      <Failed error={error} />
      {data && data.length > 0 && (
        <div className="card">
          <h2>엔진 수별 발송 지연</h2>
          <LatencyChart runs={[...data].reverse()} />
        </div>
      )}
      <div className="card">
        <table>
          <caption className="sr-only">부하 테스트 회차</caption>
          <thead>
            <tr>
              <th scope="col">날짜</th>
              <th scope="col">예약 수</th>
              <th scope="col">정류소</th>
              <th scope="col">엔진</th>
              <th scope="col">발송 수</th>
              <th scope="col">지연 중앙값</th>
              <th scope="col">지연 95%</th>
              <th scope="col">판정</th>
            </tr>
          </thead>
          <tbody>
            {data?.map((r) => (
              <tr key={r.id}>
                <td>{day(r.ranAt)}</td>
                <td>{n(r.reservations)}</td>
                <td>{n(r.stops)}</td>
                <td>
                  {r.engines}대 <span className="sub">(발송 {r.sendWorkers})</span>
                </td>
                <td>{n(r.sent)}</td>
                <td>{seconds(r.p50Ms)}</td>
                <td>{seconds(r.p95Ms)}</td>
                <td>{r.passed ? <Pill tone="ok">통과</Pill> : <Pill tone="bad">미달</Pill>}</td>
              </tr>
            ))}
            {data?.length === 0 && (
              <tr>
                <td colSpan={8} className="empty">
                  아직 결과가 없습니다. k6 실행 스크립트가 load_test_runs 테이블에 넣습니다(docs/operations.md 참고).
                </td>
              </tr>
            )}
          </tbody>
        </table>
      </div>
    </section>
  );
}

// 회차마다 중앙값·95% 막대 두 개와 목표선(5초).
function LatencyChart({ runs }: { runs: LoadTestRun[] }) {
  const w = 600,
    h = 160,
    top = 10;
  const max = Math.max(TARGET_MS * 1.2, ...runs.map((r) => r.p95Ms));
  const y = (ms: number) => top + h - (ms / max) * h;
  const slot = w / runs.length;
  const bw = Math.min(28, slot / 3);
  const summary = runs.map((r) => `${day(r.ranAt)} 엔진 ${r.engines}대: 95% ${seconds(r.p95Ms)}`).join(", ");
  return (
    <figure className="chart narrow">
      <svg viewBox={`0 0 ${w} ${h + top + 34}`} role="img" aria-label={`엔진 수별 발송 지연. ${summary}. 목표 5초.`}>
        {runs.map((r, i) => {
          const x = i * slot + slot / 2;
          return (
            <g key={r.id}>
              <rect className="col" x={x - bw - 2} y={y(r.p50Ms)} width={bw} height={top + h - y(r.p50Ms)} rx={3}>
                <title>{`중앙값 ${seconds(r.p50Ms)}`}</title>
              </rect>
              <rect
                className={r.passed ? "col peak" : "col over"}
                x={x + 2}
                y={y(r.p95Ms)}
                width={bw}
                height={top + h - y(r.p95Ms)}
                rx={3}
              >
                <title>{`95% ${seconds(r.p95Ms)}`}</title>
              </rect>
              <text x={x} y={top + h + 14} textAnchor="middle" className="tick">
                엔진 {r.engines}대
              </text>
              <text x={x} y={top + h + 28} textAnchor="middle" className="tick">
                {day(r.ranAt)}
              </text>
            </g>
          );
        })}
        <line x1={0} x2={w} y1={y(TARGET_MS)} y2={y(TARGET_MS)} className="target" />
        <text x={w - 4} y={y(TARGET_MS) - 4} textAnchor="end" className="tick">
          목표 5s
        </text>
      </svg>
      <figcaption className="legend">
        <span className="key mid" /> 중앙값 <span className="key p95" /> 95% <span className="key over" /> 목표 초과
      </figcaption>
    </figure>
  );
}
