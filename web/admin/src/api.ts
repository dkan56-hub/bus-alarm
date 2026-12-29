// 관리 API 호출. 로그인이 필요하면 Unauthorized를 던진다.
import { useCallback, useEffect, useState } from "react";

export class Unauthorized extends Error {}

export async function get<T>(path: string): Promise<T> {
  const r = await fetch("/admin/api" + path, { credentials: "same-origin" });
  if (r.status === 401) throw new Unauthorized();
  if (!r.ok) throw new Error(`${path}: ${r.status}`);
  return r.json() as Promise<T>;
}

// 쓰기 요청. X-Admin-Request는 서버의 CSRF 방어가 요구하는 헤더다.
export async function post(path: string, body?: unknown): Promise<void> {
  const r = await fetch("/admin/api" + path, {
    method: "POST",
    credentials: "same-origin",
    headers: { "X-Admin-Request": "1", "Content-Type": "application/json" },
    body: body === undefined ? undefined : JSON.stringify(body),
  });
  if (r.status === 401) throw new Unauthorized();
  if (!r.ok) throw new Error(r.status === 404 ? "이미 처리되었거나 없는 항목입니다" : `요청 실패 (${r.status})`);
}

// useLoad는 path를 읽고, refreshMs가 있으면 그 간격으로 다시 읽는다.
export function useLoad<T>(path: string, refreshMs?: number) {
  const [data, setData] = useState<T>();
  const [error, setError] = useState<Error>();
  const [at, setAt] = useState<Date>();
  const reload = useCallback(() => {
    get<T>(path).then(
      (d) => {
        setData(d);
        setError(undefined);
        setAt(new Date());
      },
      (e: Error) => {
        if (e instanceof Unauthorized) window.dispatchEvent(new Event("admin:unauthorized"));
        setError(e);
      },
    );
  }, [path]);
  useEffect(() => {
    reload();
    if (!refreshMs) return;
    const t = setInterval(reload, refreshMs);
    return () => clearInterval(t);
  }, [reload, refreshMs]);
  return { data, error, at, reload };
}

export type Me = { login: string; env: string; devNoAuth: boolean };

export type Dashboard = {
  reservations: { active: number; users: number; pausedToday: number };
  watching: { stops: number; reservations: number };
  delay: { count: number; p50Ms: number; p95Ms: number; targetMs: number };
  busApi: { used: number; limit: number; now: number };
  hourly: number[];
  engine: {
    pollWaiting: number;
    sendWaiting: number;
    dlq: number;
    instances: string[] | null;
    scheduler: string;
    cacheHits: number;
    busCalls: number;
    busErrors: number;
  };
};

export type Status = "on" | "off" | "paused_today" | "blocked";

export type Reservation = {
  id: number;
  chatTail: string;
  stopId: string;
  stopName: string;
  routeNo: string;
  weekdays: number[];
  start: string;
  end: string;
  stopsBefore: number;
  status: Status;
  sentToday: number;
  maxPerDay: number;
};

export type ReservationPage = { items: Reservation[]; total: number; page: number; pageSize: number };

export type Delivery = {
  id: number;
  sentAt: string;
  reservationId: number;
  stopName: string;
  routeNo: string;
  vehicleId: string;
  remainingStops: number | null;
  delayMs: number | null;
  result: "sent" | "blocked";
  attempts: number;
};

export type DeadJob = {
  id: string;
  at: string;
  kind: "send";
  reservationId: string;
  routeNo: string;
  chatTail: string;
  vehicleId: string;
  error: string;
  attempts: string;
};

export type AuditEntry = { id: number; actor: string; action: string; target: string; at: string };

export type LoadTestRun = {
  id: number;
  ranAt: string;
  reservations: number;
  stops: number;
  engines: number;
  sendWorkers: number;
  sent: number;
  p50Ms: number;
  p95Ms: number;
  note: string | null;
  passed: boolean;
};
