package parts

import (
	"fmt"
	"github.com/bivlabs/biv/internal/screen/folder"
	"strings"
)

type StarterCard struct{ Title, Line1, Line2, Short, Prompt string }

type StartCopy struct {
	Headline, Tagline, EmptyFolder, DeckTitle, SubHint string
	Cards                                              map[folder.Kind][3]StarterCard
	files, dirs, photos                                [2]string
	web, webImages, docs                               string
}

func (c StartCopy) summary(f folder.Facts) string {
	count := func(forms [2]string, n int) string {
		if n == 1 {
			return fmt.Sprintf(forms[0], n)
		}
		return fmt.Sprintf(forms[1], n)
	}
	files := count(c.files, f.Files)
	switch f.Kind {
	case folder.Web:
		if f.Images {
			return files + c.webImages
		}
		return files + c.web
	case folder.Photos:
		return count(c.photos, f.KindFiles)
	case folder.Docs:
		return fmt.Sprintf(c.docs, f.KindFiles)
	}
	var labels []string
	if f.Dirs > 0 {
		labels = append(labels, count(c.dirs, f.Dirs))
	}
	if f.Files > 0 {
		labels = append(labels, files)
	}
	return strings.Join(labels, " · ")
}

var koStart = StartCopy{
	Headline: "원하는 결과를 편하게 말씀해 주세요.", Tagline: "Biv가 처음부터 끝까지 만들고 직접 확인해 드려요.", EmptyFolder: "(빈 폴더)",
	DeckTitle: "이 폴더에서 바로 해 볼 수 있어요", SubHint: "  · 번호(1–3) 입력 후 Enter, 또는 아래에 바로 적어 주세요",
	files: [2]string{"파일 %d개", "파일 %d개"}, dirs: [2]string{"폴더 %d개", "폴더 %d개"}, photos: [2]string{"사진 %d장", "사진 %d장"}, web: " · 웹·앱", webImages: " · 웹 · 이미지", docs: "표 · 문서 %d개",
	Cards: map[folder.Kind][3]StarterCard{
		folder.Web: {
			{"지금 상태 살펴보기", "이 폴더의 파일과 화면을 보고", "현재 상태를 쉽게 설명해 줘",
				"이 폴더의 구성과 화면을 알기 쉽게 설명", "이 폴더의 파일과 화면을 살펴보고 현재 상태를 알기 쉽게 설명해 줘"},
			{"화면 · 기능 다듬기", "보이는 화면이나 동작의 아쉬운", "부분을 깔끔하게 손봐 줘",
				"화면·동작 중 불편한 부분을 깔끔하게 수정", "보이는 화면이나 동작 중 아쉬운 부분을 찾아 깔끔하게 다듬고 확인해 줘"},
			{"문제 · 오류 점검", "브라우저와 파일을 확인해서", "고칠 부분을 찾아 정리해 줘",
				"브라우저와 파일을 확인해 고칠 문제 찾기", "브라우저와 파일을 확인해서 고쳐야 할 문제나 오류를 찾아 정리해 줘"},
		},
		folder.Photos: {
			{"날짜 · 흐름별 정리", "사진들을 촬영 날짜와 흐름대로", "폴더별로 깔끔하게 나눠 줘",
				"촬영 날짜와 흐름에 맞게 폴더별로 정리", "이 폴더의 사진들을 촬영 날짜와 흐름에 맞게 폴더별로 깔끔하게 정리해 줘"},
			{"한눈에 보는 갤러리", "브라우저에서 바로 넘겨 볼", "깔끔한 사진 앨범을 만들어 줘",
				"브라우저에서 넘겨 보는 사진 앨범 만들기", "이 사진들을 브라우저에서 바로 넘겨 볼 수 있는 깔끔한 사진 앨범 페이지로 만들어 줘"},
			{"이름 · 크기 일괄 정리", "사진 이름을 보기 좋게 통일하고", "공유하기 좋은 크기로 정리해 줘",
				"파일 이름 통일과 공유용 크기 일괄 정리", "이 폴더의 사진 파일 이름을 보기 좋게 통일하고 공유하기 좋은 크기로 정리해 줘"},
		},
		folder.Docs: {
			{"핵심 내용 요약", "이 폴더의 문서와 자료를 읽어", "핵심 내용만 한눈에 정리해 줘",
				"문서와 자료의 핵심만 한눈에 요약 정리", "이 폴더의 문서와 자료를 읽어 핵심 내용만 한눈에 정리해 줘"},
			{"표 · 수치 한눈에 보기", "표와 숫자 데이터를 하나로 묶어", "요약표와 차트로 만들어 줘",
				"표·숫자 데이터를 요약표와 차트로 정리", "이 폴더의 표와 숫자 데이터를 하나로 묶어 보기 쉬운 요약표와 차트로 만들어 줘"},
			{"형식 통일 · 정리", "흩어진 자료들을 읽기 편한", "한 가지 형식으로 정리해 줘",
				"흩어진 자료를 한 가지 형식으로 깔끔 정리", "흩어진 문서와 자료들을 읽기 편한 한 가지 형식으로 깔끔하게 정리해 줘"},
		},
		folder.Mixed: {
			{"폴더 안 살펴보기", "이 폴더에 어떤 파일이 있는지", "종류별로 알기 쉽게 정리해 줘",
				"폴더 안 파일들을 종류별로 한눈에 정리", "이 폴더에 어떤 파일들이 있는지 종류별로 알기 쉽게 정리해 줘"},
			{"깔끔하게 정리하기", "이 폴더의 파일들을 성격에 맞게", "폴더별로 나누어 정리해 줘",
				"파일 성격에 맞게 폴더별로 깔끔히 정리", "이 폴더의 파일들을 성격에 맞게 폴더별로 깔끔하게 정리해 줘"},
			{"이 자료로 새로 만들기", "폴더에 있는 자료를 바탕으로", "보기 좋은 결과물을 만들어 줘",
				"이 자료를 바탕으로 새 결과물 만들기", "이 폴더에 있는 자료를 바탕으로 보기 좋은 결과물을 만들어 줘"},
		},
	},
}

var enStart = StartCopy{
	Headline: "Tell Biv what you want done.", Tagline: "Biv builds it end to end and checks that it works.", EmptyFolder: "(empty folder)",
	DeckTitle: "Quick ways to start in this folder", SubHint: "  · Type 1–3 + Enter, or describe anything below",
	files: [2]string{"%d file", "%d files"}, dirs: [2]string{"%d folder", "%d folders"}, photos: [2]string{"%d photo", "%d photos"}, web: " · Web / app", webImages: " · Web & images", docs: "%d docs & tables",
	Cards: map[folder.Kind][3]StarterCard{
		folder.Web: {
			{"Review what's here", "Look through these files and", "explain what's here simply",
				"Explain the layout and current state simply", "Review the files and pages in this folder and explain the current state simply."},
			{"Polish look & features", "Spot rough edges on the page", "and polish them cleanly",
				"Spot rough edges and refine the UI", "Check the pages and features for rough edges, polish them cleanly, and verify."},
			{"Check for issues", "Test the app in a browser and", "list what needs fixing",
				"Test in browser and list what needs fixing", "Check the files and open the app in a browser to find any bugs or layout issues."},
		},
		folder.Photos: {
			{"Organize by date", "Sort these photos cleanly into", "folders by date and sequence",
				"Sort photos into clean date-based folders", "Organize the photos in this folder into clean folders by date and sequence."},
			{"Build a photo gallery", "Create a clean photo album", "page to open in your browser",
				"Create a clean browser photo album page", "Build a clean photo gallery page I can open in my browser to view these photos."},
			{"Rename & resize batch", "Unify photo names and prepare", "clean sizes ready for sharing",
				"Unify filenames and prepare sharing sizes", "Rename these photos consistently and prepare clean web-friendly copies for sharing."},
		},
		folder.Docs: {
			{"Summarize key points", "Read the files here and pull", "the key points into one summary",
				"Pull the key takeaways into one summary", "Read the documents in this folder and summarize the key points clearly."},
			{"Turn tables into a view", "Combine tables and numbers", "into clear summaries and charts",
				"Combine numbers into a clear summary chart", "Combine the tables and numbers here into an easy-to-read summary report with charts."},
			{"Clean up & unify format", "Clean up scattered notes into", "one easy-to-read format",
				"Bring scattered notes into one clean format", "Clean up these scattered files into one consistent, easy-to-read format."},
		},
		folder.Mixed: {
			{"See what's inside", "Look through this folder and", "group every file by type",
				"Group and explain the files in this folder", "Look through this folder and summarize what files are here by category."},
			{"Tidy up this folder", "Sort these files neatly into", "clear subfolders by purpose",
				"Group files neatly into clear folders", "Organize the files in this folder neatly into clear subfolders by purpose."},
			{"Build from these files", "Turn the files here into a", "finished, shareable result",
				"Turn these files into a finished output", "Use the files in this folder to build a clean, shareable result."},
		},
	},
}
