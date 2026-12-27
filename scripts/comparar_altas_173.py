"""Consulta offline da #173 sobre extrato mínimo autorizado e medidor da #155."""

import argparse
import json
import re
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


def validar_instante(valor, limite):
    if valor is None:
        return None
    t = instante(valor)
    if t > limite:
        raise ValueError("instante posterior ao limite")
    return t


def perfil(c, limite):
    registro = c.get("classificacao")
    manual = c.get("perfil")
    if not registro:
        return manual
    par = registro["complexidade"] + "/" + registro["fluxo"]
    inicial = registro.get("inicial")
    if inicial and (
        inicial["complexidade"] != "media"
        or inicial["fluxo"] != "roteiro"
        or par != ALTA
    ):
        raise ValueError("escalada inválida")
    for versao in (registro, inicial):
        if versao:
            if versao["onda_id"] not in c["autorizadas"]:
                raise ValueError("classificação de onda desconhecida")
            limite = validar_instante(versao.get("registrado_em"), limite) or limite
    return "conflito" if manual and manual != par else par


def revisoes_vigentes(revisoes, fechamento):
    versoes = {}
    for entrada in revisoes:
        r = entrada.copy()
        atual = validar_instante(r["atualizada_em"], fechamento)
        original = validar_instante(r.get("registrada_em"), atual)
        r["atualizada_em"] = atual.isoformat(timespec="microseconds")
        if original:
            r["registrada_em"] = original.isoformat(timespec="microseconds")
        chave = (
            r["rodada"],
            r["atualizada_em"],
            r.get("registrada_em") or "",
            int(r.get("id") or 0),
        )
        if versoes.setdefault(chave, r) != r:
            raise ValueError("revisões conflitantes sem precedência")
    ultimas = {k[0]: versoes[k] for k in sorted(versoes)}
    return list(ultimas.values())


def inventario(dados):
    dono = dados["dono"]
    ondas = dados["ondas"]
    if not ondas or not dono or not dono.strip():
        raise ValueError("inventário sem dono ou ondas")
    for onda in ondas.values():
        if onda.get("dono") != dono:
            raise ValueError("onda de outro dono")
        if onda.get("maquina") != dados.get("maquina"):
            raise ValueError("máquina sem corte comprovado")
    fim = instante(dados["fechamento"])
    marcos = [
        validar_instante(dados.get(k), fim) for k in ("servidor", "cli", "daemon")
    ]
    corte = max(marcos) if all(marcos) else None
    vistos = set()
    linhas = []
    for n, onda in ondas.items():
        encerrada = validar_instante(onda.get("encerrada_em"), fim)
        validar_instante(onda.get("criada_em"), encerrada or fim)
        for item in onda["ciclos"]:
            c = dict(
                item,
                onda=int(n),
                autorizadas=set(map(int, ondas)),
                corte=corte,
                fechamento=fim,
            )
            m = re.fullmatch(
                r"([a-z0-9][a-z0-9_.-]*)\s*[/#]\s*(?:tg-)?([0-9]+)",
                c["us"].strip().lower(),
            )
            if (
                not m
                or int(m[2]) <= 0
                or type(c["ciclo"]) is not int
                or c["ciclo"] <= 0
            ):
                raise ValueError("identidade de ciclo inválida")
            c["us"] = f"{m[1]}/{int(m[2])}"
            chave = c["us"], c["ciclo"]
            if chave in vistos:
                raise ValueError("ciclo repetido ou transferência não conciliada")
            vistos.add(chave)
            if not set(c.get("aprovadas", [])).issubset(c.get("prs", [])):
                raise ValueError("aprovação de PR ausente do inventário")
            limite = validar_instante(c["fim"], fim) or fim
            inicio = validar_instante(c["inicio"], limite)
            plan = c.get("planejamento", {})
            fim_plan = validar_instante(plan.get("fim"), limite)
            ini_plan = validar_instante(plan.get("inicio"), fim_plan or limite)
            if fim_plan and not ini_plan:
                raise ValueError("planejamento sem início")
            impl = validar_instante(c.get("inicio_implementacao"), limite)
            c["perfil"] = perfil(c, impl or inicio or limite)
            for intervalos in c.get("intervalos", {}).values():
                for par in intervalos:
                    validar_instante(par["inicio"], validar_instante(par["fim"], fim))
            c["revisoes"] = revisoes_vigentes(c.get("revisoes", []), fim)
            primeiro = min(filter(None, [inicio, ini_plan, impl]), default=None)
            c["ordem"] = (
                primeiro or datetime.max.replace(tzinfo=UTC),
                int(n),
                m[1],
                int(m[2]),
                c["ciclo"],
            )
            c["primeiro"] = primeiro
            linhas.append(c)
    return corte, sorted(linhas, key=lambda c: c["ordem"])


def intervalos_marcos(t, fechamento):
    """Usar apenas pares unívocos com origem comprovada, sem estimativas."""
    grupos = defaultdict(lambda: defaultdict(list))
    for m in t.get("marcos") or []:
        # O fechamento limita a coleta, inclusive para um marco sem par.
        validar_instante(m.get("observado_em"), fechamento)
        chave = m["papel"], m["rodada"], m["referencia"]
        grupos[chave][m["tipo"]].append(m)
    resultado = defaultdict(list)
    for (papel, rodada, _), grupo in grupos.items():
        if not papel or rodada < 1:
            continue
        for fase, inicio, fim in (
            ("revisao", "revisao_inicio", "revisao_fim"),
            (
                {"implementacao": "execucao", "planejamento": "planejamento"}.get(
                    papel
                ),
                "despacho",
                "relatorio_disponivel",
            ),
        ):
            if not fase or len(grupo[inicio]) != 1 or len(grupo[fim]) != 1:
                continue
            a, b = grupo[inicio][0], grupo[fim][0]
            if not all(m.get("origem_em") and m.get("observado_em") for m in (a, b)):
                continue
            # A Central conserva os marcos brutos mesmo quando contabiliza
            # uma lacuna por divergência entre relógios (acumuladorFase.par).
            if any(
                instante(m["origem_em"]) > instante(m["observado_em"]) for m in (a, b)
            ):
                continue
            if instante(b["origem_em"]) < instante(a["origem_em"]):
                continue
            resultado[fase].append({"inicio": a["origem_em"], "fim": b["origem_em"]})
    return resultado


def complemento(c):
    extra = {"intervalos": dict(c.get("intervalos", {}))}
    if c.get("perfil") and c["perfil"] != "conflito":
        extra["complexidade"], extra["fluxo"] = c["perfil"].split("/")
    ex, rev = papeis(c)
    extra["papeis"] = {"executor": ex, "revisor": rev, **c.get("papeis", {})}
    for campo in (
        "defeitos_pos_aprovacao",
        "pos_aprovacao_verificada",
        "regressoes_extra",
        "recorrencia_verificada",
    ):
        if campo in c:
            extra[campo] = c[campo]
    if c.get("planejamento"):
        extra["analise_antecipada"] = c["planejamento"]
    if c["primeiro"] and c["fim"]:
        extra["intervalos"]["tempo_decorrido"] = [
            {"inicio": c["primeiro"].isoformat(), "fim": c["fim"]}
        ]
    # A #171 já une os pares por tentativa. Não somar os agregados legados
    # nem transformar mtime ou espera sem causa em tempo comprovado.
    tempos = c.get("metrica", {}).get("tempos_por_onda") or []
    fases = defaultdict(dict)
    pares = defaultdict(dict)
    lacunas = {}
    for t in tempos:
        onda = t["onda_id"]
        if onda not in c["autorizadas"]:
            raise ValueError("marcos de onda desconhecida")
        intervalos = intervalos_marcos(t, c["fechamento"])
        for fase in ("planejamento", "execucao", "revisao"):
            medida = t.get(fase, {})
            if medida.get("lacunas"):
                lacunas[onda, fase] = medida["lacunas"]
            valor = medida.get("segundos")
            if medida.get("pares") and valor is not None:
                if len(intervalos[fase]) == medida["pares"]:
                    pares[fase][onda] = intervalos[fase]
                if fases[fase].setdefault(onda, valor) != valor:
                    raise ValueError("medidas conflitantes")
    # Agregados sem extremos não admitem união exata. Conservar por onda
    # e dar precedência aos intervalos datados, unidos pela #155.
    c["marcos_por_fase"] = dict(fases)
    c["lacunas_marcos"] = lacunas
    for fase, valores in fases.items():
        if pares[fase].keys() == valores.keys():
            extra["intervalos"][fase] = [
                *extra["intervalos"].get(fase, []),
                *(iv for n in sorted(valores) for iv in pares[fase][n]),
            ]
        if (
            len(valores) == 1
            and not extra["intervalos"].get(fase)
            and not (fase == "planejamento" and c.get("planejamento", {}).get("fim"))
        ):
            extra.setdefault("tempos_s", {})[fase] = next(iter(valores.values()))
    return extra


def executar_medidor(linhas, medidor):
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
        return json.loads(saida.read_text(encoding="utf-8"))


def medir(linhas, medidor):
    if not linhas:
        return
    resultado = executar_medidor(linhas, medidor)
    indice = {(r["us"], r["ciclo"]): r for r in resultado["ciclos"]}
    for c in linhas:
        c["medicao"] = indice[c["us"], c["ciclo"]]
    corte = linhas[0]["corte"]
    selecionar(linhas, corte)
    # Não misturar a coorte com Altas antecipadas históricas ou excedentes.
    amostra = [c for c in linhas if c["situacao"] == "selecionada"]
    base = [
        c
        for c in linhas
        if c["situacao"] == "até o corte"
        and c["perfil"] in ("alta/direto", "alta/roteiro")
    ]
    if amostra:
        avaliacao = executar_medidor(amostra + base, medidor)["avaliacao_hipotese"]
        for c in amostra:
            c["avaliacao"] = avaliacao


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
    if c.get("baixa_administrativa") or c["estado"] == "cancelada":
        return "baixa ou cancelamento"
    if c["estado"] != "done" or not c["fim"]:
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
    if any(
        m.get(k + "_em_aberto") != 0 for k in ("despachos", "revisoes", "bloqueios")
    ):
        return "trabalho aberto ou sem confirmação"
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
    # Mesma definição de retry puro de eh_retry_ci_puro na #155.
    def retry(r):
        a = r.get("achados")
        return (
            r.get("resultado") == "devolvida"
            and r.get("causa_retorno") == "ci"
            and isinstance(a, dict)
            and not any(a.get(k, 0) for k in ("bloqueante", "serio", "menor"))
        )

    retries = {r["rodada"] for r in c.get("revisoes", []) if retry(r)}

    def grupo(pares):
        return " + ".join(sorted({f"{m or '?'}/{e or '?'}" for m, e in pares})) or "?"

    return (
        grupo(
            (m, e) for rodada, m, e in c.get("execucoes", []) if rodada not in retries
        ),
        grupo(
            (r.get("modelo"), r.get("esforco"))
            for r in c.get("revisoes", [])
            if r["rodada"] not in retries
        ),
    )


def por_us(itens):
    totais = defaultdict(int)
    for i in itens:
        totais[i["us"]] += i["rodadas_codigo"]
    return list(totais.values())


def resumo(linhas):
    grupos = {
        "454 Altas": [c for c in linhas if c["onda"] == 454 and c["perfil"] == ALTA],
        "457 referência": [
            c for c in linhas if c["onda"] == 457 and c.get("referencia")
        ],
        "Altas pós-corte aprovadas": [
            c
            for c in linhas
            if c["situacao"] in ("selecionada", "excedente", "US já contada")
        ],
        "Amostra": [c for c in linhas if c["situacao"] == "selecionada"],
    }
    yield "|Recorte|US/ciclos medidos|R por US|Mediana R por US|Devoluções|Classes/regressões observadas|Cobertura C/P/A|Medianas em segundos (n)|"
    yield "|---|---|---|---|---|---|---|---|"
    for nome, grupo in grupos.items():
        itens = [c["medicao"] for c in grupo if c["medicao"]["rodadas_codigo"]]
        if not itens:
            yield f"|{nome}|0/0|?|?|?|?|0/0/0|?|"
            continue
        rodadas = por_us(itens)
        cobertura = "/".join(
            str(sum(i["cobertura_recorrencia_status"] == k for i in itens))
            for k in ("completa", "parcial", "ausente")
        )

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
            f"{median(rodadas):g}|{total('devolucoes_codigo')}|{total('classes_recorrentes')}/{total('regressoes')}|{cobertura}|{' / '.join(tempos)}|"
        )


def parecer(linhas, corte):
    selecionadas = [c for c in linhas if c["situacao"] == "selecionada"]
    n = len(selecionadas)
    pendentes = [
        f"{c['us']} c{c['ciclo']}"
        for c in linhas
        if (n < 5 or c["ordem"] < selecionadas[-1]["ordem"])
        and c["situacao"]
        in (
            "classificação pendente",
            "sem conclusão",
            "sem revisão aprovada",
            "aprovação incompleta",
            "trabalho aberto ou sem confirmação",
        )
    ]
    situacao = "provisória" if pendentes else ("parcial" if n < 5 else "definida")
    yield f"Corte UTC {corte.isoformat() if corte else '?'} · {n if corte else '?'}/5 · lista {situacao}"
    if pendentes:
        yield ""
        yield (
            "Casos anteriores que podem alterar a seleção — "
            + ", ".join(pendentes)
            + "."
        )
    yield ""
    if not selecionadas:
        yield "Hipótese #155 em aberto. Nenhuma US selecionada."
        return
    a = selecionadas[0]["avaliacao"]
    alvo = a["us_elegiveis_hipotese_antecipado_alta"]
    base = a["us_elegiveis_base_alta"]
    estado = a["status"]
    if pendentes or alvo < n or not base or base < a["amostra_base_alta"]:
        estado = "inconclusiva (estudo em aberto)"
    yield (
        f"Hipótese #155 — {estado}. Pós-aprovação verificada em {alvo}/{n} US da amostra "
        f"e {base}/{a['amostra_base_alta']} da base alta direta ou roteiro. "
        f"Mediana observada de {a['mediana_rodadas_antecipado_alta']:g} rodadas frente à meta de até 4."
    )


def tabela(linhas, corte):
    selecionar(linhas, corte)
    yield from parecer(linhas, corte)
    yield ""
    yield from resumo(linhas)
    yield ""
    yield "|Onda|US/ciclo|Início UTC|Perfil|Situação|R/D|Classes/regressões|Cobertura|Segundos D/P/E/R/CI/H/C|Decorrido parcial (s)|Defeitos pós-aprovação|Executor|Revisor|"
    yield "|---|---|---|---|---|---|---|---|---|---|---|---|---|"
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
            if r["rodadas_codigo"]
            else "?"
        )
        yield (
            f"|{c['onda']}|{c['us']} c{c['ciclo']}|{inicio}|{c['perfil'] or '?'}|{c['situacao']}|{rd}|"
            f"{fmt(r['classes_recorrentes'])}/{fmt(r['regressoes'])}|{r['cobertura_recorrencia_status']}|{tempos}|"
            f"{fmt(r['tempos_s']['tempo_decorrido_parcial_complemento_s'])}|{fmt(r['defeitos_pos_aprovacao'])}|{ex}|{rev}|"
        )
        if r["rodadas_codigo"]:
            grupos[
                (
                    c["onda"],
                    c["perfil"] or ("referência" if c.get("referencia") else "?"),
                    ex,
                    rev,
                )
            ].append(r)
    yield ""
    for c in linhas:
        for (onda, fase), n in sorted(c.get("lacunas_marcos", {}).items()):
            unidade = "lacuna" if n == 1 else "lacunas"
            yield f"Marcos #171 de {c['us']} c{c['ciclo']}, onda {onda}, {fase} — {n} {unidade}."
            yield ""
        for fase, valores in c.get("marcos_por_fase", {}).items():
            detalhe = ", ".join(f"onda {n} = {v} s" for n, v in sorted(valores.items()))
            yield f"Marcos #171 de {c['us']} c{c['ciclo']} em {fase} — {detalhe}."
            yield ""
    yield "|Onda|Perfil|Executor|Revisor|Ciclos|Mediana R por US|Devoluções|"
    yield "|---|---|---|---|---|---|---|"
    for chave, itens in sorted(grupos.items()):
        yield (
            "|"
            + "|".join(map(str, chave))
            + f"|{len(itens)}|{median(por_us(itens)):g}|"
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
