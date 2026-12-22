import { useEffect, useState } from "react";
import { get, Unauthorized, type Me } from "./api";
import Dashboard from "./pages/Dashboard";
import Deliveries from "./pages/Deliveries";
import Failures from "./pages/Failures";
import LoadTests from "./pages/LoadTests";
import Login from "./pages/Login";
import Reservations from "./pages/Reservations";

// 화면은 주소의 #/이름 으로 고른다(서버는 /admin/ 하나만 내면 된다).
const PAGES = {
  dashboard: ["대시보드", Dashboard],
  reservations: ["예약", Reservations],
  deliveries: ["발송 기록", Deliveries],
  failures: ["실패 작업", Failures],
  loadtests: ["부하 테스트", LoadTests],
} as const;
type Page = keyof typeof PAGES;

const current = () => location.hash.replace(/^#\/?/, "") || "dashboard";

export default function App() {
  const [route, setRoute] = useState(current);
  const [me, setMe] = useState<Me | null>();
  useEffect(() => {
    const onHash = () => setRoute(current());
    const onUnauthorized = () => setMe(null);
    window.addEventListener("hashchange", onHash);
    window.addEventListener("admin:unauthorized", onUnauthorized);
    get<Me>("/me").then(setMe, (e) => (e instanceof Unauthorized ? setMe(null) : setMe(undefined)));
    return () => {
      window.removeEventListener("hashchange", onHash);
      window.removeEventListener("admin:unauthorized", onUnauthorized);
    };
  }, []);
  useEffect(() => {
    document.getElementById("page-title")?.focus(); // 화면을 바꾸면 제목으로 초점을 옮겨 스크린 리더가 읽게 한다
  }, [route]);

  if (route === "login" || me === null) return <Login />;
  if (me === undefined) return <p className="loading">불러오는 중…</p>;
  const page = (route in PAGES ? route : "dashboard") as Page;
  const [title, Component] = PAGES[page];
  return (
    <div className="app">
      <title>{`${title} · 버스 알림 관리`}</title>
      <a className="skip" href="#main">
        본문으로 건너뛰기
      </a>
      <nav aria-label="관리 메뉴">
        <div className="brand">🚌 버스 알림 관리</div>
        <ul>
          {(Object.keys(PAGES) as Page[]).map((k) => (
            <li key={k}>
              <a href={`#/${k}`} aria-current={k === page ? "page" : undefined}>
                {PAGES[k][0]}
              </a>
            </li>
          ))}
        </ul>
        <div className="who">
          GitHub · {me.login}
          <br />
          환경: {me.env || "–"}
          {me.devNoAuth && <div className="dev">로그인 생략(로컬 개발)</div>}
          {!me.devNoAuth && (
            <button
              type="button"
              className="link"
              onClick={() =>
                fetch("/admin/auth/logout", { method: "POST", credentials: "same-origin" }).then(() => setMe(null))
              }
            >
              로그아웃
            </button>
          )}
        </div>
      </nav>
      <main id="main">
        <Component />
      </main>
    </div>
  );
}
