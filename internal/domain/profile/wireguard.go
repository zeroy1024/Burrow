package profile

import contract "github.com/zeroy1024/Burrow/sdk/contract"

type WireGuardConfig = contract.WireGuardConfig

func DecodeWireGuardKey(value string) ([]byte, error)   { return contract.DecodeWireGuardKey(value) }
func WireGuardPublicKey(private string) (string, error) { return contract.WireGuardPublicKey(private) }
func GenerateWireGuardKey() (string, error)             { return contract.GenerateWireGuardKey() }
