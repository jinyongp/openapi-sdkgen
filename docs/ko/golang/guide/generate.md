# 생성과 검증

생성기는 애플리케이션 안에 Go 소스를 만듭니다. 모듈 설정과 첫 요청은
[첫 Go SDK](./getting-started.md)에서 시작하세요. 아래 명령은 웹훅이 포함된 Todo 명세를 사용하므로
`--with server`를 지정합니다. 수신 계약이 없는 명세에서는 생략할 수 있습니다.

## 새 출력 만들기

```sh
openapi-sdkgen generate --input ./openapi.json --target golang \
  --output ./internal/api --with server
```

출력에는 작업별 모델·클라이언트·공통 HTTP/스키마 소스와 요청한 확장이 포함됩니다.
`go.mod`와 `go.sum`은 사용자 모듈이 관리합니다. 생성된 소스는 표준 라이브러리만 사용합니다.

import 경로는 출력 위치에서 위로 올라가며 찾은 가장 가까운 `go.mod`의 `module` 값과
모듈 안의 출력 상대 경로로 정합니다. 중첩 모듈이 있으면 그 모듈을 기준으로 합니다.
별도 모듈로 배포할 소스를 미리 생성하는 경우처럼 경로를 직접 정해야 할 때는
`--go-import-path` 또는 `[golang].import_path`를 지정하세요. CLI 옵션이 설정 파일보다 우선합니다.
모듈을 찾지 못하면 명시적인 경로를 요구하며, `go.mod`를 만들거나 수정하지 않습니다.

## 기존 SDK 재생성

```sh
openapi-sdkgen generate --input ./openapi.json --target golang \
  --output ./internal/api --with server --incremental
```

문서 변경으로 깨지는 코드가 있는지 다시 생성하기 전에 확인하려면
[`compat`](./compare.md)을 실행하세요.

<!--@include: ../../_shared/ko/managed-output.md -->

## 컴파일 전 검사

```sh
openapi-sdkgen generate --input ./openapi.json --target golang \
  --output ./internal/api --with server --check
go test ./...
```

`--check`는 소스를 쓰지 않습니다. 출력 디렉터리를 지정하면 경로·내용·생성 조건·매니페스트의
차이를 검사하고, 생략하면 생성 가능 여부만 확인합니다. `--check`와 `--incremental`은 함께
쓸 수 없습니다. 성공하면 0, 실패하면 0이 아닌 종료 코드를 반환합니다. Go 컴파일이나 API 호출은 하지 않습니다.

`--output` 없이 `--check`만 실행하려면 기준 위치가 없으므로
`--go-import-path` 또는 `[golang].import_path`를 지정해야 합니다.

## 설정 파일

```toml
source = "./openapi.json"
target = "golang"
output = "./internal/api"
addons = ["server"]

[golang]
package = "api"
```

```sh
openapi-sdkgen generate --config ./openapi-sdkgen.toml --incremental
```

`--go-package`로 루트 패키지 이름을 바꿀 수 있습니다. 웹훅·콜백에는 `--with server`,
런타임 메타데이터에는 `--with metadata`를 사용하세요. CLI 옵션이 대응하는 설정 필드보다 우선합니다.
[CLI](../reference/cli.md), [원격 입력](./remote-inputs.md), [선택 생성](./selective-client.md)에서 자세히 확인하세요.
