import { useEffect, useRef, type ReactNode } from "react";

export type Tone = "ok" | "warn" | "bad";

export function Pill({ tone, children }: { tone: Tone; children: ReactNode }) {
  return <span className={`pill ${tone}`}>{children}</span>;
}

export function Header({ title, desc, children }: { title: string; desc: string; children?: ReactNode }) {
  return (
    <header className="page-head">
      <div>
        <h1 id="page-title" tabIndex={-1}>
          {title}
        </h1>
        <p className="desc">{desc}</p>
      </div>
      {children}
    </header>
  );
}

export function Failed({ error }: { error?: Error }) {
  if (!error) return null;
  return (
    <p className="error" role="alert">
      불러오지 못했습니다: {error.message}
    </p>
  );
}

// BarChart는 막대 그래프(SVG)다. 막대마다 <title>로 값을 알려 주고, 전체 요약은 label로 읽힌다.
export function BarChart({
  values,
  barLabel,
  label,
  ticks,
}: {
  values: number[];
  barLabel: (i: number) => string;
  label: string;
  ticks: { at: number; text: string }[];
}) {
  const w = 600,
    h = 140,
    gap = 3;
  const max = Math.max(1, ...values);
  const bw = w / values.length - gap;
  return (
    <figure className="chart">
      <svg viewBox={`0 0 ${w} ${h + 18}`} role="img" aria-label={label}>
        {values.map((v, i) => {
          const bh = v === 0 ? 0 : Math.max(2, (v / max) * h);
          return (
            <rect
              key={i}
              data-testid="bar"
              className={v > 0 && v >= max * 0.8 ? "col peak" : "col"}
              x={i * (bw + gap)}
              y={h - bh}
              width={bw}
              height={bh}
              rx={3}
            >
              <title>{`${barLabel(i)}: ${v}건`}</title>
            </rect>
          );
        })}
        <line x1={0} x2={w} y1={h} y2={h} className="axis-line" />
        {ticks.map((t) => (
          <text key={t.at} x={t.at * (bw + gap) + bw / 2} y={h + 14} textAnchor="middle" className="tick">
            {t.text}
          </text>
        ))}
      </svg>
    </figure>
  );
}

// Confirm은 실행 전 확인 창이다(네이티브 <dialog>: 포커스 가두기·Esc 닫기 기본 제공).
export function Confirm({
  open,
  title,
  children,
  confirmLabel,
  busy,
  error,
  onConfirm,
  onCancel,
}: {
  open: boolean;
  title: string;
  children: ReactNode;
  confirmLabel: string;
  busy?: boolean;
  error?: string;
  onConfirm: () => void;
  onCancel: () => void;
}) {
  const ref = useRef<HTMLDialogElement>(null);
  useEffect(() => {
    const d = ref.current;
    if (!d) return;
    if (open && !d.open) d.showModal();
    if (!open && d.open) d.close();
  }, [open]);
  return (
    <dialog ref={ref} className="confirm" aria-labelledby="confirm-title" onClose={onCancel}>
      <h2 id="confirm-title">{title}</h2>
      <div className="confirm-body">{children}</div>
      {error && (
        <p className="error" role="alert">
          {error}
        </p>
      )}
      <div className="confirm-actions">
        <button type="button" className="btn" onClick={onCancel} disabled={busy} autoFocus>
          취소
        </button>
        <button type="button" className="btn primary" onClick={onConfirm} disabled={busy}>
          {busy ? "처리 중…" : confirmLabel}
        </button>
      </div>
    </dialog>
  );
}
