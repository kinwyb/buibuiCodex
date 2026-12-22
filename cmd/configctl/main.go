package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"

	"github.com/kinwyb/buibuiCodex/core/config"
	"github.com/kinwyb/buibuiCodex/internal/db"
)

const defaultConfigPath = "buibui.json"

func main() {
	if err := run(os.Args[1:], os.Stdout, os.Stderr, os.Getenv); err != nil {
		fmt.Fprintln(os.Stderr, "configctl:", err)
		os.Exit(1)
	}
}

func run(args []string, stdout, stderr io.Writer, getenv func(string) string) error {
	if len(args) == 0 {
		printUsage(stderr)
		return errors.New("command is required")
	}
	switch args[0] {
	case "validate":
		return runValidate(args[1:], stdout, stderr)
	case "import":
		return runImport(args[1:], stdout, stderr, getenv)
	case "activate":
		return runActivate(args[1:], stdout, stderr, getenv)
	case "export":
		return runExport(args[1:], stdout, stderr, getenv)
	case "derive-auth-key":
		return runDeriveAuthKey(stdout, getenv)
	case "help", "-h", "--help":
		printUsage(stdout)
		return nil
	default:
		printUsage(stderr)
		return fmt.Errorf("unknown command %q", args[0])
	}
}

func runValidate(args []string, stdout, stderr io.Writer) error {
	flags := flag.NewFlagSet("validate", flag.ContinueOnError)
	flags.SetOutput(stderr)
	filePath := flags.String("file", defaultConfigPath, "runtime config file")
	if err := flags.Parse(args); err != nil {
		return err
	}
	cfg, err := config.Load(*filePath)
	if err != nil {
		return err
	}
	if err := cfg.BootstrapConfig.Validate(); err != nil {
		return err
	}
	if err := cfg.RuntimeConfig.ValidateRuntime(); err != nil {
		return err
	}
	fmt.Fprintln(stdout, "ok")
	return nil
}

func runImport(args []string, stdout, stderr io.Writer, getenv func(string) string) error {
	flags := flag.NewFlagSet("import", flag.ContinueOnError)
	flags.SetOutput(stderr)
	filePath := flags.String("file", defaultConfigPath, "runtime config file to import")
	configPath := flags.String("config", "", "bootstrap config file (defaults to --file)")
	note := flags.String("note", "", "revision note")
	if err := flags.Parse(args); err != nil {
		return err
	}
	if *configPath == "" {
		*configPath = *filePath
	}

	key, err := config.LoadConfigKey(getenv)
	if err != nil {
		return err
	}
	bootstrap, err := loadBootstrap(*configPath)
	if err != nil {
		return err
	}
	runtimeFile, err := config.Load(*filePath)
	if err != nil {
		return err
	}
	runtimeFile.ManagerConfig.Workspace = bootstrap.Workspace

	data, store, err := openConfigStore(bootstrap)
	if err != nil {
		return err
	}
	defer data.Close()
	service, err := config.NewService(store, key, bootstrap.Workspace)
	if err != nil {
		return err
	}
	revisionID, err := service.Import(context.Background(), &runtimeFile.RuntimeConfig, *note)
	if err != nil {
		return err
	}
	fmt.Fprintf(stdout, "revision=%d\n", revisionID)
	return nil
}

func runActivate(args []string, stdout, stderr io.Writer, getenv func(string) string) error {
	flags := flag.NewFlagSet("activate", flag.ContinueOnError)
	flags.SetOutput(stderr)
	configPath := flags.String("config", defaultConfigPath, "bootstrap config file")
	revisionID := flags.Uint64("revision", 0, "revision to activate")
	note := flags.String("note", "", "activation note")
	if err := flags.Parse(args); err != nil {
		return err
	}
	if *revisionID == 0 {
		return errors.New("--revision is required")
	}
	key, err := config.LoadConfigKey(getenv)
	if err != nil {
		return err
	}
	bootstrap, err := loadBootstrap(*configPath)
	if err != nil {
		return err
	}
	data, store, err := openConfigStore(bootstrap)
	if err != nil {
		return err
	}
	defer data.Close()
	service, err := config.NewService(store, key, bootstrap.Workspace)
	if err != nil {
		return err
	}
	previousRevisionID, err := service.Activate(context.Background(), *revisionID, *note)
	if err != nil {
		return err
	}
	fmt.Fprintf(stdout, "revision=%d previous=%d\n", *revisionID, previousRevisionID)
	return nil
}

func runExport(args []string, stdout, stderr io.Writer, getenv func(string) string) error {
	flags := flag.NewFlagSet("export", flag.ContinueOnError)
	flags.SetOutput(stderr)
	configPath := flags.String("config", defaultConfigPath, "bootstrap config file")
	revisionID := flags.Uint64("revision", 0, "revision to export (defaults to active)")
	if err := flags.Parse(args); err != nil {
		return err
	}
	key, err := config.LoadConfigKey(getenv)
	if err != nil {
		return err
	}
	bootstrap, err := loadBootstrap(*configPath)
	if err != nil {
		return err
	}
	data, store, err := openConfigStore(bootstrap)
	if err != nil {
		return err
	}
	defer data.Close()
	service, err := config.NewService(store, key, bootstrap.Workspace)
	if err != nil {
		return err
	}

	var runtime *config.RuntimeConfig
	if *revisionID == 0 {
		_, runtime, err = service.LoadActive(context.Background())
	} else {
		runtime, err = service.Load(context.Background(), *revisionID)
	}
	if err != nil {
		return err
	}
	config.RedactRuntime(runtime)
	encoded, err := json.MarshalIndent(runtime, "", "  ")
	if err != nil {
		return err
	}
	if _, err := stdout.Write(append(encoded, '\n')); err != nil {
		return err
	}
	return nil
}

func runDeriveAuthKey(stdout io.Writer, getenv func(string) string) error {
	key, err := config.LoadConfigKey(getenv)
	if err != nil {
		return err
	}
	authKey, err := config.DeriveAdminAuthKey(key)
	if err != nil {
		return err
	}
	fmt.Fprintln(stdout, config.EncodeAdminAuthKey(authKey))
	return nil
}

func loadBootstrap(path string) (*config.Config, error) {
	cfg, err := config.Load(path)
	if err != nil {
		return nil, err
	}
	if err := cfg.BootstrapConfig.Validate(); err != nil {
		return nil, err
	}
	return cfg, nil
}

func openConfigStore(cfg *config.Config) (*db.Data, db.IConfig, error) {
	var storage db.IStorage
	var err error
	if cfg.DataBase != nil {
		storage, err = db.NewMysqlStorage(
			cfg.DataBase.Username,
			cfg.DataBase.Password,
			cfg.DataBase.Server,
			cfg.DataBase.Database,
		)
	} else {
		storage, err = db.NewSQLiteStorage(filepath.Join(cfg.Workspace, "buibui.db"))
	}
	if err != nil {
		return nil, nil, err
	}
	data := db.NewData(storage)
	return data, data.Config(), nil
}

func printUsage(w io.Writer) {
	fmt.Fprintln(w, `usage:
  configctl validate --file buibui.json
  configctl import --file buibui.json [--config bootstrap.json] [--note text]
  configctl activate --revision N [--config bootstrap.json] [--note text]
  configctl export [--revision N] [--config bootstrap.json]
  configctl derive-auth-key`)
}
