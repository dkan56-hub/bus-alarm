import { render, screen, waitFor } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { afterEach, describe, expect, it, vi } from "vitest";
import Failures from "./Failures";

const job = {
  id: "1700000000000-0",
  at: "2026-12-22T07:38:11+09:00",
  kind: "send",
  reservationId: "655",
  routeNo: "146",
  chatTail: "4821",
  vehicleId: "V1",
  error: "telegram 502 Bad Gateway",
  attempts: "4",
};

function mockApi() {
  const calls: { url: string; init?: RequestInit }[] = [];
  vi.stubGlobal(
    "fetch",
    vi.fn(async (url: string, init?: RequestInit) => {
      calls.push({ url, init });
      if (init?.method === "POST") return new Response(null, { status: 204 });
      const body = url.endsWith("/dlq") ? [job] : [];
      return new Response(JSON.stringify(body), { status: 200 });
    }),
  );
  return calls;
}

afterEach(() => vi.unstubAllGlobals());

describe("Failures", () => {
  it("asks before retrying and sends the request with the admin header", async () => {
    const calls = mockApi();
    render(<Failures />);
    await userEvent.click(await screen.findByRole("button", { name: "다시 보내기" }));

    const dialog = screen.getByRole("dialog", { name: "다시 보내기할까요?" });
    expect(dialog.textContent).toContain("예약 #655");
    expect(calls.some((c) => c.init?.method === "POST")).toBe(false); // 확인 전에는 보내지 않는다

    await userEvent.click(screen.getAllByRole("button", { name: "다시 보내기" }).at(-1)!);
    await waitFor(() => expect(calls.some((c) => c.init?.method === "POST")).toBe(true));
    const sent = calls.find((c) => c.init?.method === "POST")!;
    expect(sent.url).toBe("/admin/api/dlq/1700000000000-0/retry");
    expect((sent.init!.headers as Record<string, string>)["X-Admin-Request"]).toBe("1");
  });

  it("does nothing when cancelled", async () => {
    const calls = mockApi();
    render(<Failures />);
    await userEvent.click(await screen.findByRole("button", { name: "버리기" }));
    await userEvent.click(screen.getByRole("button", { name: "취소" }));
    expect(calls.some((c) => c.init?.method === "POST")).toBe(false);
  });
});
