package plainwords

import "strings"

var equivalents = []struct{ ids, en, ko string }{
	{"api", "way for programs to talk|connection for programs", "프로그램끼리 대화하는 방법|프로그램 사이의 연결"},
	{"cli", "place to type instructions|typing controls", "글로 지시하는 곳|글로 쓰는 조작 화면"},
	{"sdk", "kit for making programs|set of building aids", "프로그램 제작 꾸러미|만드는 데 쓰는 도구 모음"},
	{"url", "web address|page address", "웹 주소|페이지 주소"},
	{"http,https", "way to exchange web pages|way to send web requests", "웹페이지를 주고받는 방식|웹 요청을 보내는 방식"},
	{"localhost", "this computer|this device", "이 컴퓨터|이 기기"},
	{"port", "connection point|numbered opening", "연결 지점|번호가 붙은 입구"},
	{"server,서버", "computer answering requests|program answering requests", "요청에 응답하는 컴퓨터|요청을 받는 프로그램"},
	{"terminal,터미널,shell", "place to type instructions|text controls", "지시를 입력하는 곳|글로 조작하는 화면"},
	{"command,명령어", "instruction|action to run", "지시|실행할 동작"},
	{"script,스크립트", "set of instructions|list of steps", "지시 모음|실행할 순서"},
	{"repository,repo,레포", "project collection|project folder", "프로젝트 모음|작업 폴더"},
	{"commit,커밋", "recorded change|record of changes", "변경 기록|수정한 내역"},
	{"branch,브랜치", "separate line of work|separate version", "따로 진행하는 작업|별도 버전"},
	{"merge,머지", "combine changes|bring versions together", "수정 내용 합치기|버전 합치기"},
	{"push,푸시", "send changes|share changes", "변경 내용 보내기|수정 내용 공유하기"},
	{"deploy,배포", "make available|put into use", "사용할 수 있게 하기|사용할 곳에 놓기"},
	{"build,빌드", "make a working version|prepare for use", "쓸 수 있는 버전 만들기|사용 준비"},
	{"compile,컴파일", "translate into runnable instructions|prepare to run", "실행할 수 있게 바꾸기|실행 준비"},
	{"runtime,런타임", "what runs the program|time while running", "프로그램을 실행하는 부분|실행하는 동안"},
	{"framework,프레임워크", "ready made structure|starting structure", "미리 마련된 틀|작업의 기본 틀"},
	{"library,라이브러리", "collection of reusable parts|ready made parts", "다시 쓰는 부품 모음|미리 만든 부품"},
	{"dependency,의존성", "required part|another part this needs", "필요한 부품|함께 있어야 하는 부분"},
	{"package,패키지", "bundle|group of parts", "꾸러미|부품 모음"},
	{"npm", "program for getting parts|part installer", "부품을 받는 프로그램|부품 설치 도구"},
	{"node,node.js", "program runner|place to run programs", "프로그램 실행 도구|프로그램을 실행하는 곳"},
	{"json", "structured text|text arranged by name", "이름별로 정리한 글|짜임을 갖춘 글"},
	{"html", "page structure|page description", "페이지의 뼈대|페이지 구성"},
	{"css", "page appearance rules|page styling", "페이지 모양 규칙|페이지 꾸미기"},
	{"javascript", "instructions for page behavior|page behavior language", "페이지 동작을 정하는 글|페이지 동작을 적는 말"},
	{"dom", "parts of the page|page structure", "페이지 구성 요소|페이지 구조"},
	{"localstorage,로컬스토리지", "data feature|entry handling feature", "데이터 기능|입력값을 다루는 기능"},
	{"cache,캐시", "reusable copy|copy for quicker use", "다시 쓰는 사본|빠르게 쓰기 위한 사본"},
	{"token,토큰", "piece of text|access pass", "글 조각|이용 증표"},
	{"endpoint,엔드포인트", "doorway|connection point", "요청을 받는 입구|연결 지점"},
	{"directory,디렉토리", "folder|group of files", "폴더|파일 모음"},
	{"path", "file address|way to the file", "파일 주소|파일로 가는 길"},
	{"config,설정 파일", "settings|list of settings", "설정|설정 목록"},
	{"env,environment variable,환경 변수", "named setting|setting for this program", "이름이 붙은 설정|프로그램에 주는 설정"},
	{"variable,변수", "named value|value that can change", "이름을 붙인 값|바뀔 수 있는 값"},
	{"function,함수", "reusable step|named action", "다시 쓰는 단계|이름이 붙은 동작"},
	{"tool call,도구 호출", "request for an action|use of a tool", "동작 요청|도구 사용"},
	{"thread,스레드", "conversation|line of work", "대화|작업의 줄기"},
	{"turn,턴", "round|one exchange", "한 차례|한 번의 대화"},
	{"agent,에이전트", "helper|assistant", "도우미|일을 맡은 도우미"},
	{"engine,엔진", "part doing the work|working part", "일을 하는 부분|작동 부분"},
	{"model,모델", "answering program|pattern", "답하는 프로그램|본보기"},
	{"prompt,프롬프트", "request|instructions", "요청|지시 내용"},
	{"context,컨텍스트", "background information|earlier details", "배경 정보|앞에서 나온 내용"},
	{"sandbox,샌드박스", "separate practice area|isolated workspace", "따로 둔 연습 공간|분리된 작업 공간"},
	{"git", "change tracking program|version history program", "변경 기록 프로그램|버전 기록 프로그램"},
	{"diff", "changes|comparison of versions", "변경 내용|버전 간 비교"},
}

func Choices(ids []string, korean bool) map[string][]string {
	out := make(map[string][]string, len(ids))
	for _, row := range equivalents {
		for _, id := range strings.Split(row.ids, ",") {
			for _, finding := range ids {
				if strings.EqualFold(finding, id) {
					s := row.en
					if korean {
						s = row.ko
					}
					out[finding] = strings.Split(s, "|")
				}
			}
		}
	}
	return out
}
