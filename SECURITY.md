# 보안

## 보안 문제 알리기

취약점을 찾으면 공개 이슈에 자세한 내용을 쓰지 말고, 이 저장소의 **Security** 탭 → **Report a vulnerability**(비공개 보고)로 알려 주세요. 그 메뉴가 보이지 않으면 내용 없이 "보안 문제를 알리고 싶다"는 이슈만 열어 주시면 연락 방법을 답합니다.

재현 순서, 영향, 해당 커밋을 함께 적어 주시면 빨리 볼 수 있습니다.

## 비밀 값을 커밋하지 않기

- 봇 토큰(`TELEGRAM_BOT_TOKEN`), 공공데이터포털 인증키(`BUS_API_KEY`), GitHub OAuth Client Secret, 세션 키, DB 비밀번호, 버킷 액세스 키는 `.env`(로컬)나 서버의 `app.env`·`edge.env`·`backup.env`에만 둔다. 이 파일들은 `.gitignore`에 있다(`*.env`, 예시 `*.env.example`만 커밋).
- 예시 파일(`.env.example`, `deploy/*.env.example`)에는 이름과 설명만 둔다. 실제 값을 넣지 않는다.
- 이슈·PR·로그·채팅에 토큰이나 키를 붙이지 않는다.
- 실수로 커밋하거나 붙였다면 **먼저 키를 폐기·재발급**한다(BotFather `/revoke`, data.go.kr 인증키 재발급, GitHub OAuth 앱 새 secret). 기록에서 지우는 것만으로는 안전하지 않다.
