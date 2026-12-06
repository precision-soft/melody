module github.com/precision-soft/melody/.dev/e2e/v4lib

go 1.26.0

require (
	github.com/coder/websocket v1.8.12
	github.com/precision-soft/melody/integrations/amqp/v4 v4.0.0
	github.com/precision-soft/melody/integrations/aws/s3/v4 v4.0.0
	github.com/precision-soft/melody/integrations/bunorm/migrate/v4 v4.0.0
	github.com/precision-soft/melody/integrations/bunorm/pgsql/v4 v4.0.0
	github.com/precision-soft/melody/integrations/bunorm/v4 v4.0.0
	github.com/precision-soft/melody/integrations/outbox/v4 v4.0.0
	github.com/precision-soft/melody/integrations/rueidis/v4 v4.0.0
	github.com/precision-soft/melody/integrations/websocket/v4 v4.0.0
	github.com/precision-soft/melody/v4 v4.0.0
	github.com/rabbitmq/amqp091-go v1.14.0
	github.com/uptrace/bun v1.2.17
	github.com/uptrace/bun/dialect/pgdialect v1.2.17
	github.com/uptrace/bun/driver/pgdriver v1.2.17
)

require (
	filippo.io/edwards25519 v1.1.1 // indirect
	github.com/cespare/xxhash/v2 v2.3.0 // indirect
	github.com/dustin/go-humanize v1.0.1 // indirect
	github.com/go-ini/ini v1.67.0 // indirect
	github.com/go-sql-driver/mysql v1.8.1 // indirect
	github.com/goccy/go-json v0.10.3 // indirect
	github.com/google/uuid v1.6.0 // indirect
	github.com/jinzhu/inflection v1.0.0 // indirect
	github.com/joho/godotenv v1.5.1 // indirect
	github.com/klauspost/compress v1.20.2 // indirect
	github.com/klauspost/cpuid/v2 v2.2.8 // indirect
	github.com/minio/md5-simd v1.1.2 // indirect
	github.com/minio/minio-go/v7 v7.0.77 // indirect
	github.com/puzpuzpuz/xsync/v3 v3.5.1 // indirect
	github.com/redis/rueidis v1.0.71 // indirect
	github.com/rs/xid v1.6.0 // indirect
	github.com/tmthrgd/go-hex v0.0.0-20190904060850-447a3041c3bc // indirect
	github.com/urfave/cli/v3 v3.6.1 // indirect
	github.com/vmihailenco/msgpack/v5 v5.4.1 // indirect
	github.com/vmihailenco/tagparser/v2 v2.0.0 // indirect
	go.opentelemetry.io/otel v1.47.0 // indirect
	go.opentelemetry.io/otel/trace v1.47.0 // indirect
	golang.org/x/crypto v0.59.0 // indirect
	golang.org/x/net v0.62.0 // indirect
	golang.org/x/sys v0.50.0 // indirect
	golang.org/x/text v0.44.0 // indirect
	mellium.im/sasl v0.3.2 // indirect
)

replace (
	github.com/precision-soft/melody/integrations/amqp/v4 => ../../../integrations/amqp/v4
	github.com/precision-soft/melody/integrations/aws/s3/v4 => ../../../integrations/aws/s3/v4
	github.com/precision-soft/melody/integrations/bunorm/migrate/v4 => ../../../integrations/bunorm/migrate/v4
	github.com/precision-soft/melody/integrations/bunorm/pgsql/v4 => ../../../integrations/bunorm/pgsql/v4
	github.com/precision-soft/melody/integrations/bunorm/v4 => ../../../integrations/bunorm/v4
	github.com/precision-soft/melody/integrations/outbox/v4 => ../../../integrations/outbox/v4
	github.com/precision-soft/melody/integrations/rueidis/v4 => ../../../integrations/rueidis/v4
	github.com/precision-soft/melody/integrations/websocket/v4 => ../../../integrations/websocket/v4
	github.com/precision-soft/melody/v4 => ../../../v4
)
