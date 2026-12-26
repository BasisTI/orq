"""Consulta offline da #173 sobre extrato mínimo autorizado e medidor da #155."""

import argparse
import json
import subprocess
import sys
from collections import defaultdict
from datetime import UTC, datetime
from pathlib import Path
from statistics import median
from tempfile import TemporaryDirectory

ALTA = "alta/antecipado"
FASES = (
    "tempo_decorrido",
    "planejamento",
    "execucao",
    "revisao",
    "ci",
    "espera_humana",
    "cota",
)


def instante(s):
    t = datetime.fromisoformat(s)
    if t.tzinfo is None:
        raise ValueError("instante sem fuso")
    return t.astimezone(UTC)


def perfil(c):
    # A classificação é o objeto vigente da #170, já associado ao ciclo.
    registro = c.get("classificacao")
    manual = c.get("perfil")
    if not registro:
        return manual
    if registro["onda_id"] != c["onda"]:
        raise ValueError("classificação de outra onda")
    par = registro["complexidade"] + "/" + registro["fluxo"]
    inicial = registro.get("inicial")
    if inicial and (
        inicial["onda_id"] != c["onda"]
        or inicial["complexidade"] != "media"
        or inicial["fluxo"] != "roteiro"
        or par != ALTA
    ):
        raise ValueError("escalada inválida")
    if manual and manual != par:
        return "conflito"
    return par


def inventario(dados):
    dono = dados["dono"]
    if not dono or dados["ondas"]["468"]["dono"] != dono:
        raise ValueError("dono de referência ausente ou divergente")
    fim = instante(dados["fechamento"])
    marcos = [dados.get(k) for k in ("servidor", "cli", "daemon")]
    corte = max(map(instante, marcos)) if all(marcos) else None
    if corte and corte > fim:
        raise ValueError("corte posterior ao fechamento")
    vistos = set()
    linhas = []
    for n, onda in dados["ondas"].items():
        if onda["dono"] != dono:
            raise ValueError("onda de outro dono")
        for item in onda["ciclos"]:
            c = dict(item, onda=int(n))
            chave = c["us"], c["ciclo"]
            if chave in vistos:
                raise ValueError("ciclo repetido ou transferência não conciliada")
            vistos.add(chave)
            c["perfil"] = perfil(c)
            inicios = [c["inicio"], c.get("planejamento", {}).get("inicio")]
            inicio = min((instante(t) for t in inicios if t), default=None)
            final = instante(c["fim"]) if c["fim"] else None
            if (inicio and inicio > fim) or (
                final and (final > fim or (inicio and inicio > final))
            ):
                raise ValueError("ciclo fora do período")
            if c.get("planejamento", {}).get("fim") and instante(
                c["planejamento"]["fim"]
            ) > (final or fim):
                raise ValueError("planejamento fora do período")
            versoes = {}
            for r in c.get("revisoes", []):
                k = (
                    r["rodada"],
                    r["atualizada_em"],
                    r.get("registrada_em"),
                    r.get("id"),
                )
                if versoes.setdefault(k, r) != r:
                    raise ValueError("revisões conflitantes sem precedência")
                if instante(r["atualizada_em"]) > fim:
                    raise ValueError("revisão posterior ao fechamento")
            projeto, ref = c["us"].rsplit("/", 1)
            c["ordem"] = (
                inicio or datetime.max.replace(tzinfo=UTC),
                int(n),
                projeto,
                int(ref),
                c["ciclo"],
            )
            c["primeiro"] = inicio
            linhas.append(c)
    return corte, sorted(linhas, key=lambda c: c["ordem"])


def complemento(c):
    extra = {"intervalos": dict(c.get("intervalos", {}))}
    if c.get("planejamento"):
        extra["analise_antecipada"] = c["planejamento"]
    if c["primeiro"] and c["fim"]:
        extra["intervalos"]["tempo_decorrido"] = [
            {"inicio": c["primeiro"].isoformat(), "fim": c["fim"]}
        ]
    # A #171 já une os pares por tentativa. Não somar os agregados legados
    # nem transformar mtime ou espera sem causa em tempo comprovado.
    tempos = c.get("metrica", {}).get("tempos_por_onda") or []
    if tempos:
        if len(tempos) != 1 or tempos[0]["onda_id"] != c["onda"]:
            raise ValueError("marcos de outra onda ou ambíguos")
        for fase in ("planejamento", "execucao", "revisao"):
            medida = tempos[0].get(fase, {})
            if medida.get("pares") and medida.get("segundos") is not None:
                extra.setdefault("tempos_s", {})[fase] = medida["segundos"]
    return extra


def medir(linhas, medidor):
    met = {"revisoes": [], "ciclos": []}
    rec = {"achados": [], "prs_aprovadas": []}
    extras = []
    for c in linhas:
        base = {"us": c["us"], "ciclo": c["ciclo"], "onda_id": c["onda"]}
        met["ciclos"].append({**c.get("metrica", {}), **base})
        met["revisoes"].extend({**r, **base} for r in c.get("revisoes", []))

        def pr(i):
            return f"https://example.org/piloto/projeto/pull/{i}" if i else ""

        for rodada, numero, classe, variante, regressao in c.get("achados", []):
            rec["achados"].append(
                dict(
                    base,
                    rodada=rodada,
                    pr_url=pr(numero),
                    classe_causa=str(classe),
                    variante=str(variante),
                    regressao=regressao,
                )
            )
        for numero in c.get("aprovadas", []):
            rec["prs_aprovadas"].append(dict(base, pr_url=pr(numero), vigente=True))
        extras.append(
            dict(base, prs=[pr(i) for i in c.get("prs", [])], **complemento(c))
        )
    with TemporaryDirectory() as pasta:
        cmd = [sys.executable, "-B", str(medidor)]
        for nome, valor in (
            ("metricas", met),
            ("recorrencia", rec),
            ("complemento", {"registros": extras}),
        ):
            arq = Path(pasta, nome + ".json")
            arq.write_text(json.dumps(valor), encoding="utf-8")
            cmd.extend(["--" + nome, str(arq)])
        saida = Path(pasta, "saida.json")
        subprocess.run(
            cmd + ["--saida-json", str(saida)], check=True, stdout=subprocess.DEVNULL
        )
        resultados = json.loads(saida.read_text(encoding="utf-8"))["ciclos"]
    indice = {(r["us"], r["ciclo"]): r for r in resultados}
    for c in linhas:
        c["medicao"] = indice[c["us"], c["ciclo"]]


def motivo(c, corte):
    if not c["primeiro"]:
        return "sem início"
    if not corte:
        return "corte pendente"
    if c["primeiro"] <= corte:
        return "até o corte"
    if not c["perfil"] or c["perfil"] == "conflito":
        return "classificação pendente"
    if c["perfil"] != ALTA:
        return "fora do perfil"
    if c.get("baixa_administrativa") or c["estado"] != "done" or not c["fim"]:
        return "sem conclusão"
    r = c["medicao"]
    if not r["rodadas_codigo"] or not r["aprovada_final"]:
        return "sem revisão aprovada"
    if (
        not c.get("prs")
        or set(c["prs"]) != set(c.get("aprovadas", []))
        or r["aprovacao_parcial"]
    ):
        return "aprovação incompleta"
    m = c.get("metrica", {})
    if (
        m.get("ciclo_completo") is not True
        or not r["ciclo_completo"]
        or any(
            m.get(k + "_em_aberto") != 0 for k in ("despachos", "revisoes", "bloqueios")
        )
    ):
        return "telemetria incompleta"
    return None


def selecionar(linhas, corte):
    us = set()
    for c in linhas:
        razao = motivo(c, corte)
        if not razao:
            if c["us"] in us:
                razao = "US já contada"
            elif len(us) == 5:
                razao = "excedente"
            else:
                us.add(c["us"])
                razao = "selecionada"
        c["situacao"] = razao
    return len(us)


def papeis(c):
    def grupo(pares):
        return " + ".join(sorted({f"{m or '?'}/{e or '?'}" for m, e in pares})) or "?"

    return (
        grupo((m, e) for _, m, e in c.get("execucoes", [])),
        grupo((r.get("modelo"), r.get("esforco")) for r in c.get("revisoes", [])),
    )


def resumo(linhas):
    grupos = {
        "454 Altas (ciclos)": [
            c for c in linhas if c["onda"] == 454 and c["perfil"] == ALTA
        ],
        "457 referência": [
            c for c in linhas if c["onda"] == 457 and c.get("referencia")
        ],
        "468 Altas com done": [
            c
            for c in linhas
            if c["onda"] == 468 and c["perfil"] == ALTA and c["estado"] == "done"
        ],
        "Amostra provisória": [c for c in linhas if c["situacao"] == "selecionada"],
    }
    yield "|Recorte|US/ciclos medidos|R por início|Mediana R|Devoluções|Classes/regressões observadas|Medianas em segundos (n)|"
    yield "|---|---|---|---|---|---|---|"
    for nome, grupo in grupos.items():
        itens = [c["medicao"] for c in grupo if c["medicao"]["rodadas_codigo"]]
        if not itens:
            yield f"|{nome}|0/0|?|?|?|?|?|"
            continue
        rodadas = [i["rodadas_codigo"] for i in itens]

        def total(k, itens=itens):
            valores = [i[k] for i in itens if i[k] is not None]
            return sum(valores) if valores else "?"

        tempos = []
        for fase in FASES:
            valores = [
                i["tempos_s"][fase + "_s"]
                for i in itens
                if i["tempos_s"][fase + "_s"] is not None
            ]
            tempos.append(f"{median(valores):g} ({len(valores)})" if valores else "?")
        yield (
            f"|{nome}|{len({i['us'] for i in itens})}/{len(itens)}|{', '.join(map(str, rodadas))}|"
            f"{median(rodadas):g}|{total('devolucoes_codigo')}|{total('classes_recorrentes')}/{total('regressoes')}|{' / '.join(tempos)}|"
        )


def tabela(linhas, corte):
    n = selecionar(linhas, corte)
    yield f"Corte UTC {corte.isoformat() if corte else '?'} · {n if corte else '?'}/5 · estudo em aberto"
    yield ""
    yield from resumo(linhas)
    yield ""
    yield "|Onda|US/ciclo|Início UTC|Perfil|Situação|R/D|Classes/regressões|Cobertura|Segundos D/P/E/R/CI/H/C|Executor|Revisor|"
    yield "|---|---|---|---|---|---|---|---|---|---|---|"
    grupos = defaultdict(list)

    def fmt(v):
        return "?" if v is None else str(v)

    for c in linhas:
        r = c["medicao"]
        tempos = "/".join(fmt(r["tempos_s"][f + "_s"]) for f in FASES)
        inicio = c["primeiro"].strftime("%m-%d %H:%M:%S") if c["primeiro"] else "?"
        ex, rev = papeis(c)
        rd = (
            f"{r['rodadas_codigo']}/{r['devolucoes_codigo']}"
            if c.get("revisoes")
            else "?"
        )
        yield (
            f"|{c['onda']}|{c['us']} c{c['ciclo']}|{inicio}|{c['perfil'] or '?'}|{c['situacao']}|{rd}|"
            f"{fmt(r['classes_recorrentes'])}/{fmt(r['regressoes'])}|{r['cobertura_recorrencia_status']}|{tempos}|{ex}|{rev}|"
        )
        if c.get("revisoes"):
            grupos[
                (
                    c["onda"],
                    c["perfil"] or ("referência" if c.get("referencia") else "?"),
                    ex,
                    rev,
                )
            ].append(r)
    yield ""
    yield "|Onda|Perfil|Executor|Revisor|Ciclos|Mediana R|Devoluções|"
    yield "|---|---|---|---|---|---|---|"
    for chave, itens in sorted(grupos.items()):
        yield (
            "|"
            + "|".join(map(str, chave))
            + f"|{len(itens)}|{median(i['rodadas_codigo'] for i in itens):g}|"
            f"{sum(i['devolucoes_codigo'] for i in itens)}|"
        )


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("manifesto", type=Path)
    parser.add_argument("medidor", type=Path)
    args = parser.parse_args()
    corte, linhas = inventario(json.loads(args.manifesto.read_text(encoding="utf-8")))
    medir(linhas, args.medidor)
    print("\n".join(tabela(linhas, corte)))


if __name__ == "__main__":
    main()
