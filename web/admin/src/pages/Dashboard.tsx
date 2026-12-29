import { useLoad, type Dashboard as D } from "../api";
import { clock, n, percent, seconds } from "../format";
import { BarChart, Failed, Header, Pill } from "../ui";

const REFRESH_MS = 30_000;

export default function Dashboard() {
  const { data: d, error, at } = useLoad<D>("/dashboard", REFRESH_MS);
  return (
    <section aria-labelledby="page-title">
      <Header title="대시보드" desc="지금 엔진이 잘 돌고 있는지 한눈에. 30초마다 새로고침.">
        {at && <p className="updated">마지막 갱신 {clock(at)}</p>}
      </Header>
      <Failed error={error} />
      {d && <Body d={d} />}
    </section>
  );
}

function Body({ d }: { d: D }) {
  const usedPct = percent(d.busApi.used, d.busApi.limit);
  const total = d.hourly.reduce((a, b) => a + b, 0);
  const peak = d.hourly.indexOf(Math.max(...d.hourly));
  const e = d.engine;
  const instances = e.instances ?? [];
  const polled = e.cacheHits + e.busCalls;
  const errorRate = e.busCalls > 0 ? e.busErrors / e.busCalls : 0;
  return (
    <>
      <div className="grid">
        <Kpi label="활성 예약" value={n(d.reservations.active)}>
          사용자 {n(d.reservations.users)}명 · 오늘 쉬기 {n(d.reservations.pausedToday)}건
        </Kpi>
        <Kpi label="지금 감시 중인 정류소" value={n(d.watching.stops)}>
          예약 {n(d.watching.reservations)}건을 정류소 {n(d.watching.stops)}곳으로 묶음
        </Kpi>
        <Kpi label="발송 지연 (최근 1시간)" value={d.delay.count ? seconds(d.delay.p50Ms) : "–"}>
          {d.delay.count ? (
            <>
              중앙값 · 95%: {seconds(d.delay.p95Ms)}{" "}
              {d.delay.p95Ms <= d.delay.targetMs ? (
                <Pill tone="ok">목표 {d.delay.targetMs / 1000}s 이내</Pill>
              ) : (
                <Pill tone="bad">목표 {d.delay.targetMs / 1000}s 초과</Pill>
              )}
            </>
          ) : (
            "최근 1시간 발송 없음"
          )}
        </Kpi>
        <Kpi label="공공 API 오늘 호출" value={n(d.busApi.used)}>
          한도 {n(d.busApi.limit)} · {usedPct}% · 지금 보기 {n(d.busApi.now)}회
          <div
            className="bar"
            role="progressbar"
            aria-label="공공 API 하루 한도 사용률"
            aria-valuenow={usedPct}
            aria-valuemin={0}
            aria-valuemax={100}
          >
            <i className={usedPct >= 90 ? "hot" : ""} style={{ width: `${Math.min(usedPct, 100)}%` }} />
          </div>
        </Kpi>
      </div>
      <div className="row">
        <div className="card">
          <h2>시간대별 알림 발송 수 (오늘)</h2>
          <BarChart
            values={d.hourly}
            barLabel={(i) => `${i}시`}
            label={
              total
                ? `오늘 시간대별 발송 수. 총 ${total}건, 가장 많은 시간 ${peak}시 ${d.hourly[peak]}건`
                : "오늘 발송 없음"
            }
            ticks={[0, 6, 12, 18, 23].map((h) => ({ at: h, text: `${h}시` }))}
          />
          <p className="sub">오늘 총 {n(total)}건</p>
        </div>
        <div className="card">
          <h2>엔진 상태</h2>
          <table className="kv">
            <tbody>
              <tr>
                <th scope="row">조회 큐 대기</th>
                <td>
                  <b>{n(e.pollWaiting)}</b> <Queue waiting={e.pollWaiting} />
                </td>
              </tr>
              <tr>
                <th scope="row">발송 큐 대기</th>
                <td>
                  <b>{n(e.sendWaiting)}</b> <Queue waiting={e.sendWaiting} />
                </td>
              </tr>
              <tr>
                <th scope="row">실패 큐(DLQ)</th>
                <td>
                  <b>{n(e.dlq)}</b>{" "}
                  {e.dlq === 0 ? <Pill tone="ok">정상</Pill> : <a href="#/failures" className="pill warn">확인 필요</a>}
                </td>
              </tr>
              <tr>
                <th scope="row">엔진 인스턴스</th>
                <td>
                  <b>{instances.length}</b>대 · 스케줄 담당 {e.scheduler || "–"}
                  {instances.length === 0 && (
                    <>
                      {" "}
                      <Pill tone="bad">응답 없음</Pill>
                    </>
                  )}
                  {instances.length > 0 && <div className="sub">{instances.join(", ")}</div>}
                </td>
              </tr>
              <tr>
                <th scope="row">정류소 캐시 적중 (1시간)</th>
                <td>{polled ? `${percent(e.cacheHits, polled)}%` : "–"}</td>
              </tr>
              <tr>
                <th scope="row">공공 API 오류 (1시간)</th>
                <td>
                  {n(e.busErrors)}건{" "}
                  {errorRate < 0.05 ? <Pill tone="ok">정상</Pill> : <Pill tone="warn">확인 필요</Pill>}
                </td>
              </tr>
            </tbody>
          </table>
        </div>
      </div>
    </>
  );
}

function Kpi({ label, value, children }: { label: string; value: string; children: React.ReactNode }) {
  return (
    <div className="kpi">
      <div className="l">{label}</div>
      <div className="v">{value}</div>
      <div className="s">{children}</div>
    </div>
  );
}

// ponytail: 고정 기준(100건). 부하 테스트로 정상 범위를 재면 그 값으로 바꾼다.
function Queue({ waiting }: { waiting: number }) {
  return waiting < 100 ? <Pill tone="ok">정상</Pill> : <Pill tone="warn">밀림</Pill>;
}
