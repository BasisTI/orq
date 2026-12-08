package api

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"reflect"
	"strconv"
	"time"

	"github.com/BasisTI/orq/internal/central"
	"github.com/BasisTI/orq/internal/output"
)

// Servidor é o lado do orq servidor: executa os métodos na store. A autenticação, a
// conferência do Host e a recusa de POST de outra origem são de quem o monta (web.Servidor).
type Servidor struct {
	St *central.Store
	// Parando, quando fechado, solta as esperas longas para o servidor encerrar sem demora.
	Parando <-chan struct{}
	// Log recebe as falhas do banco; nil descarta. A causa nunca traz a senha.
	Log func(format string, args ...any)
}

// intervaloAcoes é a cadência com que uma espera aberta olha o diário.
const intervaloAcoes = 300 * time.Millisecond

// Rotas registra a API de escrita e o canal do daemon.
func (s *Servidor) Rotas(mux *http.ServeMux) {
	mux.HandleFunc("POST "+RotaRPC+"{metodo}", s.rpc)
	mux.HandleFunc("POST "+RotaAcoes, s.acoes)
}

func (s *Servidor) logf(format string, args ...any) {
	if s.Log != nil {
		s.Log(format, args...)
	}
}

// VersaoAntiga devolve a versão informada pelo cliente quando ela é menor que a deste servidor
// (caso cliente_desatualizado).
func VersaoAntiga(r *http.Request) (int, bool) {
	h := r.Header.Get(CabecalhoVersao)
	if h == "" {
		return 0, false
	}
	v, err := strconv.Atoi(h)
	if err != nil || v < 1 || v >= Versao {
		return 0, false
	}
	return v, true
}

// ConferirVersao recusa o pedido sem o cabeçalho (que um formulário de página não consegue pôr)
// ou de outra versão da API.
func ConferirVersao(w http.ResponseWriter, r *http.Request) bool {
	h := r.Header.Get(CabecalhoVersao)
	if h == "" {
		EscreverErro(w, http.StatusBadRequest, &output.Error{Code: "uso", Cause: "pedido sem o cabeçalho " + CabecalhoVersao, Exit: output.ExitUsage})
		return false
	}
	v, err := strconv.Atoi(h)
	switch {
	case err != nil || v > Versao:
		EscreverErro(w, http.StatusConflict, servidorDesatualizado(fmt.Sprintf("o cliente fala a API %s e este servidor, a %d", h, Versao)))
		return false
	case v < Versao:
		EscreverErro(w, http.StatusConflict, &output.Error{Code: "cliente_desatualizado", Cause: fmt.Sprintf("o cliente fala a API %d e o servidor, a %d", v, Versao),
			Recovery: "atualize este orq com orq upgrade", Exit: output.ExitConflict})
		return false
	}
	return true
}

func servidorDesatualizado(causa string) *output.Error {
	return &output.Error{Code: "servidor_desatualizado", Cause: causa, Recovery: "atualize o orq do servidor e reinicie o orq servidor", Exit: output.ExitConflict}
}

func (s *Servidor) anotarAPIDesatualizada(r *http.Request) {
	if s.St == nil {
		return
	}
	v, antiga := VersaoAntiga(r)
	if !antiga {
		return
	}
	ctx := ComMaquina(r)
	if _, ok := central.UsuarioDoContexto(ctx); !ok {
		return
	}
	_ = s.St.RegistrarAPIDesatualizada(ctx, v, Versao)
}

func (s *Servidor) rpc(w http.ResponseWriter, r *http.Request) {
	s.anotarAPIDesatualizada(r)
	if !ConferirVersao(w, r) {
		return
	}
	nome := r.PathValue("metodo")
	if !Atende(nome) {
		EscreverErro(w, http.StatusNotFound, servidorDesatualizado("este servidor não tem o método "+strconv.Quote(nome)))
		return
	}
	var p pedido[json.RawMessage]
	if err := Decodificar(http.MaxBytesReader(w, r.Body, LimiteCorpo), &p); err != nil {
		var grande *http.MaxBytesError
		if errors.As(err, &grande) {
			EscreverErro(w, http.StatusRequestEntityTooLarge, &output.Error{Code: "uso", Cause: "pedido grande demais", Exit: output.ExitUsage})
			return
		}
		EscreverErro(w, http.StatusBadRequest, &output.Error{Code: "uso", Cause: "pedido que não é JSON", Exit: output.ExitUsage})
		return
	}
	m := reflect.ValueOf(s.St).MethodByName(nome)
	t := m.Type()
	if len(p.Args) != t.NumIn()-1 {
		EscreverErro(w, http.StatusBadRequest, servidorDesatualizado(fmt.Sprintf("%s espera %d argumentos e recebeu %d", nome, t.NumIn()-1, len(p.Args))))
		return
	}
	ctx := comMaquina(r)
	in := []reflect.Value{reflect.ValueOf(ctx)}
	for i, bruto := range p.Args {
		tipo := t.In(i + 1)
		// Um parâmetro any (o valor do cache) segue como o JSON que veio, para a store gravar os
		// mesmos bytes que gravaria com o valor do cliente.
		if tipo.Kind() == reflect.Interface {
			v := reflect.Zero(tipo)
			if string(bytes.TrimSpace(bruto)) != "null" {
				v = reflect.ValueOf(bruto)
			}
			in = append(in, v)
			continue
		}
		v := reflect.New(tipo)
		if err := Decodificar(bytes.NewReader(bruto), v.Interface()); err != nil {
			EscreverErro(w, http.StatusBadRequest, servidorDesatualizado(fmt.Sprintf("%s: argumento %d que este servidor não entende: %v", nome, i+1, err)))
			return
		}
		in = append(in, v.Elem())
	}
	out := m.Call(in)
	if n := len(out); n > 0 && t.Out(n-1) == reflect.TypeOf((*error)(nil)).Elem() {
		if err, _ := out[n-1].Interface().(error); err != nil {
			s.Falha(w, ctx, nome, err)
			return
		}
		out = out[:n-1]
	}
	res := make([]any, len(out))
	for i, v := range out {
		res[i] = v.Interface()
	}
	responder(w, map[string]any{"result": res})
}

func (s *Servidor) acoes(w http.ResponseWriter, r *http.Request) {
	s.anotarAPIDesatualizada(r)
	if !ConferirVersao(w, r) {
		return
	}
	var p struct {
		Desde    int64 `json:"desde"`
		EsperaMS int64 `json:"espera_ms"`
	}
	if err := Decodificar(http.MaxBytesReader(w, r.Body, 4<<10), &p); err != nil {
		EscreverErro(w, http.StatusBadRequest, &output.Error{Code: "uso", Cause: "pedido que não é JSON", Exit: output.ExitUsage})
		return
	}
	espera := min(max(time.Duration(p.EsperaMS)*time.Millisecond, 0), EsperaMaxima)
	prazo := time.NewTimer(espera)
	defer prazo.Stop()
	t := time.NewTicker(intervaloAcoes)
	defer t.Stop()
	desde := p.Desde
	ctx := comMaquina(r)
	for {
		a, err := s.St.AcoesDesde(ctx, desde)
		if err != nil {
			s.Falha(w, ctx, "acoes", err)
			return
		}
		if a.Alguma() {
			responder(w, a)
			return
		}
		desde = a.Cursor
		select {
		case <-t.C:
			continue
		case <-prazo.C:
		case <-s.Parando:
		case <-r.Context().Done():
			return
		}
		responder(w, a)
		return
	}
}

// Falha devolve o erro da store. A causa de banco fora do alcance cita o servidor e o usuário do
// Postgres: fica no log do servidor.
func (s *Servidor) Falha(w http.ResponseWriter, ctx context.Context, onde string, err error) {
	if ctx.Err() != nil {
		return
	}
	e := *output.AsError(err)
	status := http.StatusInternalServerError
	switch e.Code {
	case "banco_indisponivel":
		s.logf("api: %s: %s: %s", onde, e.Code, e.Cause)
		e.Cause, e.Recovery = "o orq servidor não conseguiu falar com o banco", "veja o log do orq servidor"
		status = http.StatusServiceUnavailable
	case "banco_ocupado":
		status = http.StatusServiceUnavailable
	case "banco_somente_leitura", "versao_do_banco":
		e.Recovery = "o orq servidor está numa versão anterior à do banco: atualize-o e reinicie-o"
		status = http.StatusServiceUnavailable
	case "inesperado":
		s.logf("api: %s: %s", onde, e.Cause)
	case central.CodigoSomenteComunicacao:
		status = http.StatusForbidden
	default:
		switch e.Exit {
		case output.ExitUsage:
			status = http.StatusBadRequest
		case output.ExitNotFound:
			status = http.StatusNotFound
		case output.ExitConflict:
			status = http.StatusConflict
		}
	}
	EscreverErro(w, status, &e)
}

// Decodificar lê um JSON só, recusando campo desconhecido: um cliente mais novo não perde dado em
// silêncio. Os números de um map[string]any seguem como vieram.
func Decodificar(r io.Reader, v any) error {
	d := json.NewDecoder(r)
	d.DisallowUnknownFields()
	d.UseNumber()
	if err := d.Decode(v); err != nil {
		return err
	}
	if d.More() {
		return errors.New("sobra depois do JSON")
	}
	return nil
}

func responder(w http.ResponseWriter, v any) {
	var b bytes.Buffer
	enc := json.NewEncoder(&b)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(v); err != nil {
		EscreverErro(w, http.StatusInternalServerError, &output.Error{Code: "inesperado", Cause: err.Error(), Exit: output.ExitUnexpected})
		return
	}
	w.Header().Set("Content-Type", "application/json")
	_, _ = w.Write(b.Bytes())
}

// EscreverErro responde o envelope de erro da API.
func EscreverErro(w http.ResponseWriter, status int, e *output.Error) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(map[string]erroFio{"error": {Code: e.Code, Cause: e.Cause, Recovery: e.Recovery, Exit: e.Exit}})
}
