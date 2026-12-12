<p align="center">
  <picture>
    <source media="(prefers-color-scheme: dark)" srcset="docs/assets/biv-lockup-dark.svg">
    <source media="(prefers-color-scheme: light)" srcset="docs/assets/biv-lockup-light.svg">
    <img alt="Biv" src="docs/assets/biv-lockup-light.svg" width="180">
  </picture>
</p>

<p align="center">
  <b>의도를 말하면, 스스로 순서를 정해 만들고 되는지 확인해요.</b><br>
  쉬운 말로 결과를 먼저 알려 주고, 확인한 것과 확인하지 못한 것을 나눠 말해요.
</p>

<p align="center">
  <a href="#설치">설치</a> ·
  <a href="#처음-실행">처음 실행</a> ·
  <a href="#더-보기">더 보기</a> ·
  <a href="README.md">English</a>
</p>

> [!NOTE]
> **공개 베타예요.** 지금 바로 쓸 수 있고, 앞으로 계속 바뀌어요. 문제가 생기면 [Issues](https://github.com/bivlabs/biv/issues)에 알려 주세요.

Apple silicon Mac의 원하는 폴더에서 Biv를 열고 하고 싶은 일을 편하게 말해 보세요. Biv는 이 컴퓨터에서 실행되며, 개발 지식이 없어도 이해할 수 있게 결과를 정리해 알려 드려요.

### 결과부터 쉽게 말하는 말투

<p>
  <picture>
    <source media="(prefers-color-scheme: dark)" srcset="docs/assets/how-voice-ko-dark.svg">
    <img src="docs/assets/how-voice-ko-light.svg" width="640" alt="Biv가 말하는 방식: 쉬운 말로 부탁하면 작업을 확인한 뒤 자주 쓰는 기술 용어 약 70개를 쉬운 말로 바꿔요(직접 쓴 단어와 코드·인용·파일 경로는 그대로 둬요). 바뀐 결과, 확인한 내용, 확인하지 못한 내용 세 부분으로 안내하고, 자세한 기록은 Ctrl+O로 볼 수 있어요.">
  </picture>
</p>

Biv는 어떻게 열면 되는지, 이제 무엇을 할 수 있는지부터 일상어로 먼저 알려 줘요. 설명 속에 자주 나오는 어려운 기술 용어는 쉬운 표현으로 바꿔 보여 주고(직접 쓴 단어나 코드·인용·파일 경로는 그대로 둬요), 마지막에는 실제로 확인한 내용과 확인하지 못한 내용을 나눠서 말해 줘요. 자세한 실행 기록은 언제든 `Ctrl+O`로 볼 수 있고, 화면 언어는 `/language`로 한국어와 영어를 바꿀 수 있어요.

> **나:** `가격표를 보기 좋게 정리해 줘`\
> **Biv:** `price-list.html`을 열어 보세요. 가격을 한 줄로 정리하고 저렴한 순으로 정렬했어요.\
> **확인한 내용** · 동작을 확인했어요 · **확인하지 못한 내용:** 인쇄 화면

### 시작 전 의도를 맞추는 인터뷰

<p>
  <picture>
    <source media="(prefers-color-scheme: dark)" srcset="docs/assets/how-interview-ko-dark.svg">
    <img src="docs/assets/how-interview-ko-light.svg" width="640" alt="시작 전 의도를 맞추는 인터뷰(화면 대화 전용): 간단하고 분명한 요청은 바로 시작하고, 정할 게 있거나 빈 폴더에서는 추천·직접 적기·Esc Biv에게 맡기기가 있는 시작 전 확인 카드를 보여 줘요. 새 기능이나 새 결과물에서는 제가 이해한 게 맞나요? 카드를 확인한 뒤 약속한 범위에 맞춰 만들고 확인해요.">
  </picture>
</p>

간단하고 분명한 일은 바로 시작해요. 정해야 할 것이 남아 있는 큰 일이거나 빈 폴더에서 시작할 때는, 실제로 눈앞에 바뀔 부분만 골라 짧은 질문 카드로 한 번에 하나씩 물어봐요. 질문마다 **(추천)** 선택지가 맨 위에 있고, <b>직접 적기...</b>로 원하는 답을 쓰거나 `Esc`로 **Biv에게 맡기기**를 고를 수 있어요. 새 기능이나 새 결과물을 만들기 전에는 **제가 이해한 게 맞나요?** 카드로 범위를 한 번 보여 주고, **맞아요, 시작해 주세요**를 고르거나 다른 부분을 적어 바로잡은 뒤에 작업을 시작해요.

> **나:** `우리 빵집 예약 페이지 만들어 줘`\
> **시작 전 확인 · 1:** 누가 주로 예약하나요? — `동네 단골 손님 (추천)` · `직접 적기...` · `Esc Biv에게 맡기기`\
> **제가 이해한 게 맞나요?** 만들 것 · 쓸 사람 · 이렇게 확인해요 → **맞아요, 시작해 주세요**

### 직접 보고 고칠 수 있는 기억

<p>
  <picture>
    <source media="(prefers-color-scheme: dark)" srcset="docs/assets/how-memory-ko-dark.svg">
    <img src="docs/assets/how-memory-ko-light.svg" width="640" alt="Biv의 기억이 어떨 때 저장되고, 어떨 때 끌어쓰고, 어떻게 관리되는지 보여 주는 그림이에요. &quot;앞으로는 … 기억해 줘&quot;처럼 직접 부탁하면 적은 말 그대로 저장하고, 다른 대화로 옮기거나 조용해지면 묻지 않고 배경에서 조용히 익혀요(대화 남기지 않기 대화나 화면 없이 실행한 요청에서는 저장하지 않아요). Biv는 요청마다 이 폴더에 적용되는 늘 쓰는 기억(기억해 달라고 한 내용이나 프로젝트의 목표·제약·규칙 등)을 함께 보내요. 이 폴더에서만 쓰는 기억도 있고 어디서나 쓰는 기억도 있어요. 그 밖에 요청과 관련해 꺼낸 기억도 함께 보내는데, &quot;기억 N건을 참고했어요 · 뭘 기억하고 있어?라고 물으면 볼 수 있어요&quot;에서 N은 이렇게 따로 꺼낸 기억의 수예요. 기억은 참고용일 뿐 실행 승인은 아니에요. 오래된 기억에는 &quot;오래됐을 수 있음&quot;이라고 표시해요. &quot;뭘 기억하고 있어?&quot;로 기억하고 있는 내용을 열어 출처·범위 확인과 바꾸기 · 잊기 · 그대로 두기 · 다시 기억하기를 할 수 있고, &quot;… 잊어 줘&quot;는 되살릴 수 있으며, &quot;기억 전부 지워줘&quot;는 미리 보기 후 두 번 확인해 영구 삭제되고, 대화 남기지 않기는 새로 익히지 않고 나갈 때 삭제(7일 복구)돼요. 이 컴퓨터 ~/.biv에 내 계정만 읽을 수 있게 보관되며 암호화되어 있지는 않아요.">
  </picture>
</p>

`앞으로는 … 기억해 줘`처럼 부탁한 취향을 저장하고, 다른 대화로 옮기거나 대화가 멈춘 뒤에도 방해하지 않고 배경에서 조용히 익혀요. Biv는 기억해 달라고 한 내용이나 프로젝트의 목표·제약·규칙 같은 늘 쓰는 기억을 적용되는 범위에 맞춰 요청마다 함께 보내요. 요청과 관련해 따로 꺼낸 기억도 함께 보내고, 답변에 `기억 N건을 참고했어요`라고 바로 알려 줘요. 이 N에는 늘 쓰는 기억이 들어가지 않아요. 새로 익힌 기억은 따로 “어디서나”라고 말하지 않으면 그 폴더에만 남고, 이 컴퓨터의 `~/.biv` 안에 내 계정만 읽을 수 있는 파일로 보관돼요. 암호화되어 있지는 않아요. 대화창에 `뭘 기억하고 있어?`만 적어 보내면 **기억하고 있는 내용** 화면이 열려 어디서 나온 기억인지 확인하고 하나만 **잊기**로 뺄 수 있어요(언제든 되살릴 수 있어요). 모두 지우려면 `기억 전부 지워줘`만 적어 보내고 두 번 확인하면 돼요. 이 대화는 남기지 말라고 말하면 그 대화에서는 새로 기억하지도 않아요.

> **나:** `뭘 기억하고 있어?`\
> **기억하고 있는 내용:** *요약은 짧은 표로 정리* — `직접 말함 · 이 폴더`\
> **잊기** 선택 → `이 기억을 잊었어요. 언제든 다시 기억하게 할 수 있어요.`

## 설치

```sh
curl -fsSL https://github.com/bivlabs/biv/releases/latest/download/install.sh | sh
```

Apple silicon Mac용이에요. Biv를 `~/.biv`에 설치하고 바로 `biv setup`으로 이어져요. 받아 둔 소스에서 직접 빌드하려면 [설치와 제거](docs/install-and-remove.md#build-from-a-clone)를 봐 주세요.

## 처음 실행

1. **`biv setup`을 마쳐요.**
   ```sh
   biv setup
   ```
   설치 명령이 이어서 시작해 주고, 여러 번 실행해도 괜찮아요. Biv를 쓸 준비를 하고 ChatGPT 로그인이나, 설치된 Claude Code를 통한 Claude 연결을 안내해요. 나중에 Biv 안에서 `/login`으로 연결해도 돼요. 로그인하면 입력한 내용, Biv가 작업하며 읽은 내용(파일, 명령 결과, 웹 페이지, 화면 사진), 적용되는 늘 쓰는 기억과 따로 꺼낸 관련 기억이 본인 계정과 해당 회사 약관에 따라 로그인한 회사로 전달돼요. Biv 프로젝트로는 아무것도 보내지 않아요([자세히](SECURITY.md#security-model-in-short)).
2. **폴더를 열고 `biv`를 실행해요.**
   ```sh
   cd your-project
   biv
   ```
   홈 폴더에서 열면 내 파일 전체가 아니라 `~/Biv`에서 작업하고, 그렇다고 알려 줘요.
3. **원하는 일을 적고 `Enter`를 눌러요.** `Ctrl+P`로 결과를 바로 열고, `Ctrl+O`로 자세히 볼 수 있어요(`Esc`로 돌아와요). 빈 칸에서 `?`를 누르면 모든 키를 볼 수 있어요.

Biv가 이 컴퓨터에 두는 것은 모두 `~/.biv`에 있어요. 프로그램, 대화와 기억과 로그인 정보, 설정, 보내지 않은 초안, 스킬이에요.
Biv를 지우려면 `biv setup --login-start off`와 `biv-core stop`을 실행하고, `~/.biv`를 삭제한 뒤 셸 시작 파일에서 Biv가 표시해 둔 줄을 지우면 돼요([자세한 순서](docs/install-and-remove.md#remove-biv)).

## 더 보기

이 README와 [Biv Core 소개](core/README.ko.md)는 한국어로도 있어요. `docs/` 아래 안내서는 영어로 되어 있어요.

- [Biv Core](core/README.ko.md)가 이 컴퓨터에서 작업을 실행하고 로그인 정보를 맡아요. 그래서 Biv는 계정 정보를 보관하지 않고, 창을 닫아도 작업은 멈추지 않아요. 고급 사용자를 위한 [모델 자리](core/README.ko.md#모델-자리)도 있어요.
- [설치와 제거](docs/install-and-remove.md): 소스에서 빌드하기, setup이 하는 일, 저장 위치, 로그인할 때 켜기, 복구, 화면 설정.
- [안전과 승인](docs/safety.md): Biv가 위험한 행동 전에 묻는 경우와 답하는 방법.
- Biv 쓰기: [화면과 키](docs/tui.md) · [명령](docs/commands.md) · [로그인](docs/auth.md) · [스킬](docs/skills.md) · [이미지 만들기와 수정](docs/images.md) · [모델·effort·권한](docs/models-and-permissions.md) · [점검](docs/doctor.md) · [스크립트와 자동화](docs/cli.md)
- 동작 방식: [Biv에 작업 맡기기](docs/unified-work.md) · [목표 정책](docs/goal-policy.md) · [마무리 의도 비교](docs/intent-comparison.md) · [메모리 정책](docs/memory-policy.md) · [메모리 되돌아보기](docs/memory-reflection.md) · [기본 작업 방식](docs/native-work.md) · [런타임 설정](docs/runtime-controls.md) · [Biv Core 연결](docs/shared-runtime.md) · [클라이언트 계약](docs/client-interface.md) · [첫 화면 항목](docs/design-payloads.md)
- 이 프로젝트는 풀 리퀘스트 대신 이슈만 받아요([CONTRIBUTING.md](CONTRIBUTING.md)). 보안 문제는 [SECURITY.md](SECURITY.md)에 적힌 대로 비공개로 알려 주세요.
- Biv는 [Apache License 2.0](LICENSE.md)을 따라요. Copyright (c) 2026 DoYeon Kim. 라이선스 조건에 따라 상업적 이용, 수정과 재배포가 허용돼요. 외부 라이선스는 [THIRD_PARTY_NOTICES.md](THIRD_PARTY_NOTICES.md)에 있어요.
