package main

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"time"

	driver "github.com/adbc-drivers/redis/go"
	"github.com/apache/arrow-adbc/go/adbc"
	"github.com/apache/arrow-go/v18/arrow/memory"
	redis "github.com/redis/go-redis/v9"
)

func main() {
	if err := run(); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}
func run() error {
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	uri := os.Getenv("REDIS_URL")
	o, err := redis.ParseURL(uri)
	if err != nil {
		return err
	}
	o.Protocol = 3
	o.MaxRetries = -1
	o.DisableIdentity = true
	c := redis.NewClient(o)
	defer c.Close()
	if err = c.Ping(ctx).Err(); err != nil {
		return fmt.Errorf("direct native authentication: %w", err)
	}
	limits, err := c.Do(ctx, "ARROW.LIMITS", "direct:{bench}:probe").Text()
	if err != nil {
		return err
	}
	var l map[string]int64
	if err = json.Unmarshal([]byte(limits), &l); err != nil {
		return err
	}
	fmt.Printf("Direct native PING and ARROW.LIMITS succeeded; row ceiling=%d\n", l["hash-insert-max-rows"])
	fmt.Println("Native CONFIG port:", c.ConfigGet(ctx, "port").Val())
	if err = c.Do(ctx, "FT.CREATE", "direct_probe_idx", "ON", "HASH", "PREFIX", 1, "direct:{bench}:", "SCHEMA", "id", "NUMERIC").Err(); err != nil {
		return fmt.Errorf("direct Search DDL: %w", err)
	}
	if err = c.Do(ctx, "FT.DROPINDEX", "direct_probe_idx").Err(); err != nil {
		return err
	}
	opts := map[string]string{adbc.OptionKeyURI: uri, driver.OptionStringBackend: "arrow", driver.OptionStringFlex: "false", driver.OptionStringSchemaOwnership: "managed", driver.OptionStringLiveTables: "false", driver.OptionStringTelemetryEnabled: "false", driver.OptionStringTelemetryInstallationID: "direct-benchmark", driver.OptionStringTelemetryTrafficClass: "ci"}
	db, err := driver.NewDriver(memory.DefaultAllocator).NewDatabaseWithContext(ctx, opts)
	if err != nil {
		return fmt.Errorf("direct driver database: %w", err)
	}
	defer db.Close(context.Background())
	conn, err := db.Open(ctx)
	if err != nil {
		return fmt.Errorf("direct driver connection: %w", err)
	}
	defer conn.Close(context.Background())
	st, err := conn.NewStatement(ctx)
	if err != nil {
		return err
	}
	defer st.Close(context.Background())
	for _, q := range []string{"CREATE TABLE direct_probe (id BIGINT, value TEXT)", "INSERT INTO direct_probe VALUES (1,'one'),(2,'two')"} {
		if err = st.SetSqlQuery(ctx, q); err != nil {
			return err
		}
		if _, err = st.ExecuteUpdate(ctx); err != nil {
			return fmt.Errorf("direct driver SQL execution: %w", err)
		}
	}
	if err = st.SetSqlQuery(ctx, "SELECT id,value FROM direct_probe"); err != nil {
		return err
	}
	reader, _, err := st.ExecuteQuery(ctx)
	if err != nil {
		return err
	}
	defer reader.Release()
	n := int64(0)
	for reader.Next() {
		n += reader.RecordBatch().NumRows()
	}
	if err = reader.Err(); err != nil {
		return err
	}
	if n != 2 {
		return fmt.Errorf("driver read count %d", n)
	}
	fmt.Println("Direct native Search DDL and updated driver load/read succeeded.")
	return nil
}
