module github.com/xraph/trove/drivers/sftpdriver

go 1.26.0

require (
	github.com/pkg/sftp v1.13.7
	github.com/stretchr/testify v1.12.1
	github.com/xraph/trove v1.8.0
	golang.org/x/crypto v0.56.0
)

require (
	github.com/kr/fs v0.1.0 // indirect
	go.yaml.in/yaml/v3 v3.0.5 // indirect
	golang.org/x/sys v0.48.0 // indirect
)

replace github.com/xraph/trove => ../..
