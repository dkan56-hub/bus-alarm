import { useState } from "react";
import { post, useLoad, type AuditEntry, type DeadJob } from "../api";
import { clock, day } from "../format";
import { Confirm, Failed, Header } from "../ui";

type Op = "retry" | "discard";
const OP: Record<Op, string> = { retry: "다시 보내기", discard: "버리기" };
const ACTION: Record<string, string> = {
  "dlq.retry": "실패 작업 다시 보내기",
  "dlq.discard": "실패 작업 버리기",
  "reservation.on": "예약 켜기",
  "reservation.off": "예약 끄기",
};

export default function Failures() {
  const jobs = useLoad<DeadJob[]>("/dlq");
  const audit = useLoad<AuditEntry[]>("/audit");
  const [pending, setPending] = useState<{ job: DeadJob; op: Op }>();
  const [busy, setBusy] = useState(false);
  const [actionError, setActionError] = useState<string>();

  const run = async () => {
    if (!pending) return;
    setBusy(true);
    try {
      await post(`/dlq/${encodeURIComponent(pending.job.id)}/${pending.op}`);
      setPending(undefined);
    } catch (e) {
      setActionError((e as Error).message);
    } finally {
      setBusy(false);
      jobs.reload();
      audit.reload();
    }
  };
  const ask = (job: DeadJob, op: Op) => {
    setActionError(undefined);
    setPending({ job, op });
  };

  return (
    <section aria-labelledby="page-title">
      <Header title="실패 작업" desc="재시도를 다 써서 실패 큐(DLQ)로 간 작업. 원인을 보고 다시 보내거나 버림." />
      <Failed error={jobs.error} />
      <div className="card">
        <table>
          <caption className="sr-only">실패 작업 목록</caption>
          <thead>
            <tr>
              <th scope="col">들어온 시각</th>
              <th scope="col">종류</th>
              <th scope="col">대상</th>
              <th scope="col">사용자</th>
              <th scope="col">마지막 오류</th>
              <th scope="col">시도</th>
              <th scope="col">
                <span className="sr-only">동작</span>
              </th>
            </tr>
          </thead>
          <tbody>
            {jobs.data?.map((j) => (
              <tr key={j.id}>
                <td>
                  <span className="sub">{day(j.at)}</span> {clock(j.at)}
                </td>
                <td>발송</td>
                <td>
                  #{j.reservationId} · {j.routeNo || "?"} <span className="sub">({j.vehicleId})</span>
                </td>
                <td>…{j.chatTail}</td>
                <td className="err-text">{j.error}</td>
                <td>{j.attempts || "–"}</td>
                <td className="actions">
                  <button className="btn" type="button" onClick={() => ask(j, "retry")}>
                    다시 보내기
                  </button>
                  <button className="btn" type="button" onClick={() => ask(j, "discard")}>
                    버리기
                  </button>
                </td>
              </tr>
            ))}
            {jobs.data?.length === 0 && (
              <tr>
                <td colSpan={7} className="empty">
                  실패 작업이 없습니다.
                </td>
              </tr>
            )}
          </tbody>
        </table>
      </div>

      <div className="card">
        <h2>실행 기록</h2>
        <Failed error={audit.error} />
        <table>
          <caption className="sr-only">운영자 실행 기록(최근 50건)</caption>
          <thead>
            <tr>
              <th scope="col">시각</th>
              <th scope="col">누가</th>
              <th scope="col">무엇</th>
              <th scope="col">대상</th>
            </tr>
          </thead>
          <tbody>
            {audit.data?.map((a) => (
              <tr key={a.id}>
                <td>
                  <span className="sub">{day(a.at)}</span> {clock(a.at)}
                </td>
                <td>{a.actor}</td>
                <td>{ACTION[a.action] ?? a.action}</td>
                <td>{a.action.startsWith("reservation") ? `예약 #${a.target}` : a.target}</td>
              </tr>
            ))}
            {audit.data?.length === 0 && (
              <tr>
                <td colSpan={4} className="empty">
                  아직 실행 기록이 없습니다.
                </td>
              </tr>
            )}
          </tbody>
        </table>
      </div>

      <Confirm
        open={!!pending}
        title={pending ? `${OP[pending.op]}할까요?` : ""}
        confirmLabel={pending ? OP[pending.op] : ""}
        busy={busy}
        error={actionError}
        onConfirm={run}
        onCancel={() => setPending(undefined)}
      >
        {pending && (
          <p>
            예약 #{pending.job.reservationId} · {pending.job.routeNo} · 차량 {pending.job.vehicleId}
            <br />
            {pending.op === "retry"
              ? "발송 큐에 다시 넣습니다. 사용자에게 알림이 한 번 더 갈 수 있습니다."
              : "이 작업을 지웁니다. 되돌릴 수 없습니다."}{" "}
            실행 기록에 남습니다.
          </p>
        )}
      </Confirm>
    </section>
  );
}
