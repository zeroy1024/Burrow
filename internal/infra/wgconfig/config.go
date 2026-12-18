package wgconfig

import wg "github.com/zeroy1024/Burrow/sdk/wgconfig"

type Config = wg.Config
type Credential = wg.Credential

const MaxConfigSize = wg.MaxConfigSize

func DecodeKey(value string) ([]byte, error)        { return wg.DecodeKey(value) }
func PublicKey(private string) (string, error)      { return wg.PublicKey(private) }
func GenerateKey() (string, error)                  { return wg.GenerateKey() }
func SplitList(value string) []string               { return wg.SplitList(value) }
func Parse(data []byte) (Config, Credential, error) { return wg.Parse(data) }
