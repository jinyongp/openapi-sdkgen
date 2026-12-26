# 호환되지 않는 SDK 변경 확인하기

새 OpenAPI 문서로 SDK를 업데이트하기 전에 `compat`으로 무엇이 달라지는지 확인하세요.
두 문서에서 생성되는 선언을 비교해, SDK를 쓰는 코드가 깨지는 변경을 알려줍니다.

## 두 문서 비교하기 {#compare}

지금 쓰는 SDK를 만들 때 사용한 문서를 `--baseline`에, 새 문서를 `--input`에
지정합니다.

```sh
openapi-sdkgen compat \
  --baseline ./openapi-old.yaml \
  --input ./openapi.yaml \
  --target golang
```

다음은 새 문서에서 `dueAt`이 `null`이 될 수 있게 바뀌고, `title`의 설명이 사라지고,
선택 파라미터 `cursor`가 추가된 예입니다.

```text
BREAKING type-changed:models.TaskOutput.DueAt
  GET /tasks (listTasks)
  - string
  + types.Nullable[string]

WARNING documentation-changed:models.TaskOutput.Title
  GET /tasks (listTasks)
  - Title shown in the task list.

COMPATIBLE field-added:models.ListTasksQuery.Cursor
  GET /tasks (listTasks)
  + types.Optional[string]

1 breaking, 0 acknowledged, 1 warning, 1 compatible
```

변경마다 첫 줄에 분류와 ID가 나옵니다. 그 아래에 영향을 받는 API, 이전 선언, 새 선언이
이어집니다. 이 명령은 SDK를 생성하거나 갱신하지 않으며, `go.mod`나 import 경로도 필요하지
않습니다.

두 문서 모두 파일, URL, 표준 입력(`-`)으로 지정할 수 있습니다. 기본 브랜치에 있는
문서와 비교하려면 다음과 같이 실행하세요.

```sh
git show origin/main:openapi.yaml | \
  openapi-sdkgen compat --baseline - --input ./openapi.yaml --target golang
```

이 방법은 문서가 파일 하나일 때 쓸 수 있습니다. 문서가 다른 파일을 참조한다면 그 파일들도
모두 이전 버전으로 꺼내야 합니다. 그러지 않으면 이전 문서를 새 파일과 함께 읽게 되어, 참조한
파일에서 바뀐 내용을 보고하지 못합니다.

```sh
git worktree add ../api-main origin/main
openapi-sdkgen compat \
  --baseline ../api-main/openapi.yaml \
  --input ./openapi.yaml \
  --target golang
```

## 분류 기준 {#classes}

`breaking`은 코드가 컴파일되지 않거나, 지금까지 쓰던 입력을 SDK가 거부할 수 있는
변경입니다.

- 호출 방법, 메서드, 필드, 상수가 사라지거나 이름이 바뀜
- 타입이나 함수 시그니처가 바뀜
- 필수 입력이 추가됨
- API를 호출할 때 전에는 없어도 되던 인증 정보가 필요해짐
- 오류 코드의 분류가 바뀜

`warning`은 타입은 그대로이고 설명이 바뀌거나 사라진 변경입니다. `format`과 `pattern`,
`maximum` 같은 제약 조건이 바뀐 경우도 여기에 들어갑니다.

`compatible`은 API, 응답 필드, 선택 입력, 상수, 메서드가 추가되기만 한 변경입니다.

분류는 코드에서 쓰는 타입을 기준으로 합니다. Go는 타입을 이름으로 구분하므로, 필드가
`string`에서 `models.TimestampOutput`으로 바뀌면 둘 다 문자열을 담더라도 `breaking`입니다.
기존 이름이 별칭으로 남아 있으면 변경으로 보지 않습니다. 생성 대상에 따라 결과가 다를 수
있으니, 여러 언어의 SDK를 쓴다면 각각 비교하세요.

응답에 새 열거형 값이 추가되어도 Go 코드는 그대로 컴파일되므로 `compatible`입니다.
`switch` 문에서 모르는 값을 처리하는지는 직접 확인하세요.

`compat`은 선언을 비교할 뿐, 서버의 동작은 확인하지 않습니다. `pattern`이나 `format`이
바뀌어도 Go 타입은 그대로라서 `warning`으로 표시하지만, 서버가 이전에 받던 값을 거부할
수도 있습니다.

## 사용하는 API만 비교하기 {#selection}

설정 파일로 SDK를 생성하고 있다면 그 파일을 그대로 쓸 수 있습니다. 새 문서, 생성 대상,
선택한 API를 설정에서 읽습니다.

```sh
openapi-sdkgen compat --baseline ./openapi-old.yaml --config ./openapi-sdkgen.toml
```

`--operation listTasks`나 `--route 'GET /tasks/{task-id}'`로 직접 고를 수도 있습니다.
선택한 API가 새 문서에 없으면 `operation-removed`로 보고합니다. 두 문서 어디에도 없는
API를 선택했을 때만 오류가 납니다.

## 웹훅이나 콜백이 있는 문서 {#handlers}

문서에 웹훅이나 콜백이 있으면 SDK를 생성할 때처럼 `--with server`를 지정하세요. 설정 파일의
`addons`에 `server`가 있으면 따로 지정하지 않아도 됩니다.

```sh
openapi-sdkgen compat \
  --baseline ./openapi-old.yaml \
  --input ./openapi.yaml \
  --target golang \
  --with server
```

이제 보고서에 웹훅과 콜백 핸들러의 변경도 나옵니다. 다음은 새 문서에서 웹훅의 `completed`
필드가 `status`로 바뀐 예입니다.

```text
BREAKING field-removed:models.WebhookTodoCompletedPostBody.Completed
  #/webhooks/todoCompleted/post
  - bool

COMPATIBLE field-added:models.WebhookTodoCompletedPostBody.Status
  #/webhooks/todoCompleted/post
  + string

1 breaking, 0 acknowledged, 0 warning, 1 compatible
```

웹훅과 콜백을 받을 URL은 애플리케이션에서 정하므로, 보고서에는 URL 대신 문서 안의 위치가
표시됩니다.

핸들러는 요청을 읽고 응답을 만듭니다. API를 호출할 때와 방향이 반대라서 다음과 같이
분류합니다.

- 요청 필드가 추가되면 `compatible`, 사라지거나 선택 항목이 되면 `breaking`
- 선택 응답 필드가 추가되면 `compatible`, 필수 응답 필드가 추가되면 `breaking`
- 선언된 응답이 사라지면 해당 생성자도 없어지므로 `breaking`
- 요청을 보내는 쪽에 전에는 없어도 되던 인증 정보가 필요해지면 `breaking`

비교할 API를 고르면 콜백은 그 API의 콜백과 거기서 참조하는 공용 콜백만 비교합니다. 웹훅은
항상 비교합니다.

## CI에서 확인하기 {#ci}

보고서에 `breaking` 변경이 있으면 명령이 실패합니다. 받아들이기로 한 변경은 ID를
`--acknowledge`에 지정하세요.

```sh
openapi-sdkgen compat \
  --baseline ./openapi-old.yaml \
  --config ./openapi-sdkgen.toml \
  --acknowledge type-changed:models.TaskOutput.DueAt
```

ID에 공백이나 괄호가 있으면 작은따옴표로 감싸세요. 변경이 여러 개면 옵션을 반복합니다.
받아들인 변경도 보고서에는 계속 표시됩니다. 더 이상 해당하는 변경이 없는 ID는 따로
알려주므로 그때 지우면 됩니다.

스크립트에서는 `--format json`을 사용하세요. 변경마다 ID, 분류, API, 이전 선언과 새 선언을
출력합니다. 전체 옵션과 필드는 [CLI 레퍼런스](../reference/cli.md#compat)에 있습니다.
