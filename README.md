# bus-alarm

한 번 예약하면 매일 정해진 시간대에 서버가 버스를 대신 지켜보다가 텔레그램으로 알려 주는 예약형 버스 도착 알림 서비스.

- 기획·결정의 정본: 비공개 Notion SSOT(ADR 포함)
- 구성: 텔레그램 봇(예약 요청·응답), 운영자 관리 페이지, 서버(알림 API + 알림 엔진, PostgreSQL, Redis)
- 언어: Go(API·엔진), React + TypeScript(관리 페이지)
