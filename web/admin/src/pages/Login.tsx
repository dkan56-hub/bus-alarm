export default function Login() {
  return (
    <main className="login">
      <div className="box">
        <div className="logo" aria-hidden="true">
          🚌
        </div>
        <h1>버스 알림 관리</h1>
        <p className="sub">운영자 전용. 허용된 GitHub 계정만 들어올 수 있습니다.</p>
        <a className="gh" href="/admin/auth/login">
          GitHub로 로그인
        </a>
      </div>
    </main>
  );
}
