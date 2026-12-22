package busapi

// 서울특별시 버스정보 Open API(ws.bus.go.kr) 클라이언트. 인증키는 data.go.kr에서 받는다.
//
//	도착 조회: 정류소정보조회 서비스(data.go.kr 15000303) getStationByUid
//	  http://api.bus.go.kr/contents/sub02/getStationByUid.html
//	정류소 마스터: 노선정보조회 서비스(data.go.kr 15000193) getBusRouteList, getStaionByRoute
//	  http://api.bus.go.kr/contents/sub02/getBusRouteList.html, .../getStaionByRoute.html
//	결과 코드(headerCd): http://api.bus.go.kr/contents/sub02/errGuide.html
//
// 문서상 출력은 XML이다. ws.bus.go.kr은 http만 받는다(https 연결 안 됨, 2026-12-22 확인).

import (
	"context"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"sort"
	"strconv"
	"strings"

	"github.com/dkan56-hub/bus-alarm/internal/domain"
)

// 엔진이 구분해서 처리하는 오류. 결과 없음(headerCd 4, 23)은 오류가 아니라 빈 목록이다.
var (
	ErrAuth  = errors.New("bus api: 인증 실패(키 미등록·사용 중지·활용 신청 안 됨)")
	ErrQuota = errors.New("bus api: 요청 한도 초과")
)

const SeoulURL = "http://ws.bus.go.kr/api/rest"

type Seoul struct {
	BaseURL string // 기본 SeoulURL
	Key     string // data.go.kr 일반 인증키
	HTTP    *http.Client
}

type seoulResult struct {
	Header struct {
		Code string `xml:"headerCd"`
		Msg  string `xml:"headerMsg"`
	} `xml:"msgHeader"`
	Body struct {
		Items []seoulItem `xml:"itemList"`
	} `xml:"msgBody"`
}

// seoulItem은 쓰는 필드만 담는다. 세 오퍼레이션의 itemList 필드를 함께 둔다.
type seoulItem struct {
	// getStationByUid
	RtNm    string `xml:"rtNm"` // 노선명(DB관리용). getBusRouteList의 busRouteNm과 같은 값
	VehID1  string `xml:"vehId1"`
	ArrMsg1 string `xml:"arrmsg1"`
	VehID2  string `xml:"vehId2"`
	ArrMsg2 string `xml:"arrmsg2"`
	// getBusRouteList, getStaionByRoute
	BusRouteID string `xml:"busRouteId"`
	BusRouteNm string `xml:"busRouteNm"`
	// getStaionByRoute
	Seq       string `xml:"seq"`
	StationNm string `xml:"stationNm"`
	ArsID     string `xml:"arsId"` // 정류소 고유번호(5자리). getStationByUid의 arsId
}

// call은 오퍼레이션 하나를 부르고 결과 코드를 오류로 바꾼다.
func (s *Seoul) call(ctx context.Context, path string, q url.Values) ([]seoulItem, error) {
	key := s.Key
	if strings.Contains(key, "%") { // data.go.kr의 '인코딩' 키를 넣었으면 풀어서 한 번만 인코딩되게 한다
		if k, err := url.QueryUnescape(key); err == nil {
			key = k
		}
	}
	q.Set("serviceKey", key)
	base := s.BaseURL
	if base == "" {
		base = SeoulURL
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, base+path+"?"+q.Encode(), nil)
	if err != nil {
		return nil, errors.New("bus api: bad request")
	}
	resp, err := s.HTTP.Do(req)
	if err != nil {
		var ue *url.Error
		if errors.As(err, &ue) { // 주소에 인증키가 들어 있으므로 오류 문자열에서 뺀다
			return nil, fmt.Errorf("bus api %s: %w", path, ue.Err)
		}
		return nil, err
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, 8<<20))
	if err != nil {
		return nil, err
	}
	return parseSeoul(resp.StatusCode, body)
}

func parseSeoul(status int, body []byte) ([]seoulItem, error) {
	switch {
	// 키가 틀리면 게이트웨이가 XML 대신 401 JSON을 준다(2026-12-22 실제 호출로 확인).
	case status == http.StatusUnauthorized || status == http.StatusForbidden:
		return nil, ErrAuth
	case status == http.StatusTooManyRequests:
		return nil, ErrQuota
	case status != http.StatusOK:
		return nil, fmt.Errorf("bus api: status %d", status)
	}
	var r seoulResult
	if err := xml.Unmarshal(body, &r); err != nil {
		return nil, fmt.Errorf("bus api: xml: %w", err)
	}
	switch r.Header.Code {
	case "0":
		return r.Body.Items, nil
	case "4", "23": // 결과 없음, 버스 도착 정보 없음
		return nil, nil
	case "5", "6", "7": // 인증키 없음, 등록되지 않은 키, 사용 중지된 키
		return nil, ErrAuth
	case "8": // 요청 제한 초과
		return nil, ErrQuota
	default:
		return nil, fmt.Errorf("bus api: headerCd %s %s", r.Header.Code, r.Header.Msg)
	}
}

// Arrivals는 정류소(arsId) 하나를 지나는 모든 노선의 도착 예정 버스(노선당 최대 2대)를 한 번에 가져온다.
func (s *Seoul) Arrivals(ctx context.Context, arsID string) ([]domain.Arrival, error) {
	items, err := s.call(ctx, "/stationinfo/getStationByUid", url.Values{"arsId": {arsID}})
	if err != nil {
		return nil, err
	}
	return seoulArrivals(items), nil
}

func seoulArrivals(items []seoulItem) []domain.Arrival {
	var out []domain.Arrival
	for _, it := range items {
		for _, b := range [][2]string{{it.VehID1, it.ArrMsg1}, {it.VehID2, it.ArrMsg2}} {
			n, ok := RemainingStops(b[1])
			if ok && b[0] != "" && b[0] != "0" {
				out = append(out, domain.Arrival{RouteNo: it.RtNm, VehicleID: b[0], RemainingStops: n, Minutes: Minutes(b[1])})
			}
		}
	}
	return out
}

var stopsBeforeRe = regexp.MustCompile(`\[(\d+)번째 전\]`)

// RemainingStops는 도착 메시지(arrmsg)에서 남은 정류장 수를 읽는다.
// 문서에 숫자 필드가 없고 메시지 예시가 "10분1초후 [6번째 전]", "곧 도착", "출발대기"이다.
// 예시에서 [N번째 전]은 staOrd(요청 정류소 순번) - sectOrd(버스 현재 구간 순번)와 같다.
// "곧 도착"은 0, 그 밖(출발대기·운행종료·회차대기 등)은 아직 오는 버스가 아니라 false.
func RemainingStops(msg string) (int, bool) {
	if m := stopsBeforeRe.FindStringSubmatch(msg); m != nil {
		n, err := strconv.Atoi(m[1])
		return n, err == nil
	}
	if strings.Contains(msg, "곧 도착") {
		return 0, true
	}
	return 0, false
}

var etaRe = regexp.MustCompile(`^\D*?(?:(\d+)분)?(?:(\d+)초)?후`)

// Minutes는 도착 메시지의 "26분후", "3분12초후", "45초후"에서 도착까지 약 몇 분인지 읽는다(반올림, 최소 1).
// 시간이 없으면("곧 도착" 등) 0.
func Minutes(msg string) int {
	m := etaRe.FindStringSubmatch(msg)
	if m == nil || (m[1] == "" && m[2] == "") {
		return 0
	}
	min, _ := strconv.Atoi(m[1])
	sec, _ := strconv.Atoi(m[2])
	return max((min*60+sec+30)/60, 1)
}

// Route는 노선 하나다. Name은 rtNm·busRouteNm(예: "146")이고 예약의 route_no로 쓴다.
type Route struct{ ID, Name string }

// RouteStop은 노선이 지나는 정류소 하나(순서대로)다.
type RouteStop struct{ ArsID, Name string }

// Routes는 서울 버스 노선 목록이다. getBusRouteList는 검색어(strSrch)가 필수라 숫자 0~9로 10번 찾아 합친다.
// 검색은 부분 일치다(2026-12-22 실제 호출: "1"에 N6701·강남10 등이 나옴, 합치면 1,355개 = 서울 노선 + 경기·인천 노선).
// ponytail: 숫자가 없는 노선 이름은 빠진다(실제 목록에서는 보지 못함).
// RouteListCalls는 Routes 한 번의 호출 수다.
const RouteListCalls = 10

func (s *Seoul) Routes(ctx context.Context) ([]Route, error) {
	seen := map[string]bool{}
	var out []Route
	for d := '0'; d <= '9'; d++ {
		items, err := s.call(ctx, "/busRouteInfo/getBusRouteList", url.Values{"strSrch": {string(d)}})
		if err != nil {
			return out, err
		}
		for _, it := range items {
			if it.BusRouteID != "" && it.BusRouteNm != "" && !seen[it.BusRouteID] {
				seen[it.BusRouteID] = true
				out = append(out, Route{ID: it.BusRouteID, Name: it.BusRouteNm})
			}
		}
	}
	return out, nil
}

// RouteStops는 노선 하나(호출 1회)가 지나는 정류소를 순번대로 돌려준다. 정류소 번호가 없는 곳(가상 정류소 등)은 뺀다.
func (s *Seoul) RouteStops(ctx context.Context, routeID string) ([]RouteStop, error) {
	items, err := s.call(ctx, "/busRouteInfo/getStaionByRoute", url.Values{"busRouteId": {routeID}})
	if err != nil {
		return nil, err
	}
	return seoulRouteStops(items), nil
}

var arsIDRe = regexp.MustCompile(`^\d{5}$`)

func seoulRouteStops(items []seoulItem) []RouteStop {
	sort.SliceStable(items, func(i, j int) bool { return atoi(items[i].Seq) < atoi(items[j].Seq) })
	var out []RouteStop
	for _, it := range items {
		if arsIDRe.MatchString(it.ArsID) {
			out = append(out, RouteStop{ArsID: it.ArsID, Name: it.StationNm})
		}
	}
	return out
}

func atoi(s string) int { n, _ := strconv.Atoi(s); return n }
