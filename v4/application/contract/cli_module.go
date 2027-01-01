package contract

import (
    clicontract "github.com/precision-soft/melody/v4/cli/contract"
    kernelcontract "github.com/precision-soft/melody/v4/kernel/contract"
)

type CliModule interface {
    Module
    RegisterCliCommands(kernelInstance kernelcontract.Kernel, registrar CliCommandRegistrar)
}

/* CliCommandRegistration is what one AddCliCommand registers. */
type CliCommandRegistration struct {
    /* Command is registered as given; a nil one is refused. */
    Command clicontract.Command
}

/* CliCommandRegistrar is handed to a module for the length of RegisterCliCommands; AddCliCommand after the hook returned panics, since a command added then would never be registered. */
type CliCommandRegistrar interface {
    AddCliCommand(registration CliCommandRegistration)
}
