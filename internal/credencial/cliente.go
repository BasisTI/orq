package credencial

import "github.com/BasisTI/orq/internal/api"

// Cliente monta o cliente do orq servidor com a credencial desta máquina, que se renova pelo
// próprio cliente.
func Cliente(env func(string) string, endereco string, o api.Opcoes) (*api.Cliente, error) {
	c := Nova(env, endereco)
	if o.Maquina.Chave == "" {
		m, err := Maquina(env)
		if err != nil {
			return nil, err
		}
		o.Maquina = m
	}
	o.Credencial = c
	cli, err := api.Novo(endereco, o)
	if err != nil {
		return nil, err
	}
	c.Renovador = cli
	return cli, nil
}

// ClienteSomenteLeitura monta um cliente HTTP estritamente somente leitura para pré-voo:
// não cria maquina.id, não adquire login.lock, não renova token e usa apenas rotas /api/v1/preflight/*.
func ClienteSomenteLeitura(env func(string) string, endereco string, o api.Opcoes) (*api.Cliente, error) {
	if o.Maquina.Chave == "" {
		m, ok, err := MaquinaSomenteLeitura(env)
		if err != nil {
			return nil, err
		}
		if ok {
			o.Maquina = m
		}
	}
	o.Credencial = NovaSomenteLeitura(env, endereco)
	o.SomenteLeitura = true
	return api.Novo(endereco, o)
}
