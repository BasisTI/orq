package credencial

import "github.com/BasisTI/orq/internal/api"

// Cliente monta o cliente do orq servidor com a credencial desta máquina, que se renova pelo
// próprio cliente.
func Cliente(env func(string) string, endereco string, o api.Opcoes) (*api.Cliente, error) {
	c := Nova(env, endereco)
	o.Credencial = c
	cli, err := api.Novo(endereco, o)
	if err != nil {
		return nil, err
	}
	c.Renovador = cli
	return cli, nil
}
