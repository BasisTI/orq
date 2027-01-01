#!/usr/bin/env python3
"""Valida o site estático do orq (site/) para GitHub Pages.

Verifica:
1. Presença de arquivos obrigatórios (index.html, .nojekyll).
2. Estrutura HTML básica, acessibilidade mínima (lang, title, viewport, alt em img, sem style= inline).
3. Caminhos internos relativos (compatíveis com /orq/ e domínio customizado), assets existentes e âncoras #id válidas.
4. Simulação HTTP local em 127.0.0.1 montando site/ sob o subcaminho /orq/.
5. Ausência de URLs ou termos privados internos da rede corporativa.
"""

from __future__ import annotations

import http.server
import pathlib
import re
import socketserver
import sys
import threading
import urllib.error
import urllib.parse
import urllib.request
from html.parser import HTMLParser


ROOT = pathlib.Path(__file__).resolve().parent.parent
SITE_DIR = ROOT / "site"
BASE_PREFIX = "/orq"

TERMOS_PROIBIDOS = [
    "agile.basis.com.br",
    "cedagente",
    "supernova",
    "sgo.stg.basis.com.br",
    "basis/iac/",
]


class SiteHTMLParser(HTMLParser):
    def __init__(self) -> None:
        super().__init__(convert_charrefs=True)
        self.html_lang: str | None = None
        self.has_title = False
        self.in_title = False
        self.title_text = ""
        self.has_viewport = False
        self.has_main = False
        self.ids: set[str] = set()
        self.links: list[tuple[str, str, str]] = []  # (tag, attr, value)
        self.imgs_without_alt: list[str] = []
        self.inline_styles: list[str] = []
        self.inline_scripts = 0

    def handle_starttag(self, tag: str, attrs: list[tuple[str, str | None]]) -> None:
        attr_map = {k.lower(): (v or "") for k, v in attrs}
        t = tag.lower()

        if t == "html":
            self.html_lang = attr_map.get("lang")
        elif t == "title":
            self.in_title = True
        elif t == "meta" and attr_map.get("name", "").lower() == "viewport":
            self.has_viewport = True
        elif t == "main":
            self.has_main = True

        if "id" in attr_map and attr_map["id"]:
            self.ids.add(attr_map["id"])

        if "style" in attr_map:
            self.inline_styles.append(f"<{t} style=...>")

        if t == "script" and "src" not in attr_map:
            self.inline_scripts += 1

        if t == "img" and "alt" not in attr_map:
            self.imgs_without_alt.append(attr_map.get("src", "<sem src>"))

        for attr in ("href", "src"):
            if attr in attr_map and attr_map[attr]:
                self.links.append((t, attr, attr_map[attr]))

    def handle_endtag(self, tag: str) -> None:
        if tag.lower() == "title":
            self.in_title = False
            if self.title_text.strip():
                self.has_title = True

    def handle_data(self, data: str) -> None:
        if self.in_title:
            self.title_text += data


def is_external(url: str) -> bool:
    return url.startswith(("http://", "https://", "mailto:", "tel:"))


def make_prefix_handler(site_dir: pathlib.Path, prefix: str):
    class PrefixHandler(http.server.SimpleHTTPRequestHandler):
        def translate_path(self, path: str) -> str:
            parsed = urllib.parse.urlsplit(path).path
            if parsed == prefix:
                parsed = "/"
            elif parsed.startswith(prefix + "/"):
                parsed = parsed[len(prefix) :]
            else:
                # Força 404 para qualquer acesso fora do prefixo /orq/
                return str(site_dir / "__fora_do_prefixo_inexistente__")
            rel = parsed.lstrip("/")
            return str((site_dir / rel).resolve())

        def log_message(self, format: str, *args) -> None:
            return

    return PrefixHandler


def validar() -> list[str]:
    erros: list[str] = []

    if not SITE_DIR.is_dir():
        return [f"diretório ausente: {SITE_DIR}"]

    index_path = SITE_DIR / "index.html"
    if not index_path.is_file():
        erros.append("arquivo obrigatório ausente: site/index.html")
    if not (SITE_DIR / ".nojekyll").is_file():
        erros.append("arquivo obrigatório ausente: site/.nojekyll")
    if erros:
        return erros

    # 1. Varredura de termos proibidos em todos os arquivos de texto de site/
    for arquivo in sorted(SITE_DIR.rglob("*")):
        if not arquivo.is_file():
            continue
        if arquivo.suffix.lower() in {".html", ".css", ".js", ".svg", ".md", ".txt", ".json"}:
            texto = arquivo.read_text(encoding="utf-8")
            texto_lower = texto.lower()
            for termo in TERMOS_PROIBIDOS:
                if termo.lower() in texto_lower:
                    erros.append(
                        f"termo interno proibido '{termo}' encontrado em {arquivo.relative_to(ROOT)}"
                    )

    # 2. Parse de todos os HTMLs de site/
    html_files = sorted(SITE_DIR.rglob("*.html"))
    ativos_locais: set[str] = set()

    for html_file in html_files:
        rel_html = html_file.relative_to(SITE_DIR)
        conteudo = html_file.read_text(encoding="utf-8")
        parser = SiteHTMLParser()
        parser.feed(conteudo)

        if not parser.html_lang:
            erros.append(f"{rel_html}: atributo lang ausente em <html>")
        if not parser.has_title:
            erros.append(f"{rel_html}: <title> ausente ou vazio")
        if not parser.has_viewport:
            erros.append(f"{rel_html}: <meta name=\"viewport\"> ausente")
        if not parser.has_main:
            erros.append(f"{rel_html}: landmark <main> ausente")
        if parser.imgs_without_alt:
            erros.append(f"{rel_html}: <img> sem atributo alt: {parser.imgs_without_alt}")
        if parser.inline_styles:
            erros.append(f"{rel_html}: estilos inline encontrados: {parser.inline_styles}")
        if parser.inline_scripts > 0:
            erros.append(f"{rel_html}: {parser.inline_scripts} <script> inline encontrado(s)")

        for tag, attr, valor in parser.links:
            if is_external(valor):
                continue
            if valor.startswith("#"):
                alvo_id = valor[1:]
                if alvo_id and alvo_id not in parser.ids:
                    erros.append(f"{rel_html}: âncora '{valor}' não aponta para nenhum id na página")
                continue
            if valor.startswith("/"):
                erros.append(
                    f"{rel_html}: caminho absoluto '{valor}' em <{tag} {attr}=...> quebra sob {BASE_PREFIX}/; use caminho relativo"
                )
                continue

            parsed = urllib.parse.urlsplit(valor)
            caminho_alvo = (html_file.parent / parsed.path).resolve()
            try:
                rel_alvo = caminho_alvo.relative_to(SITE_DIR.resolve())
            except ValueError:
                erros.append(f"{rel_html}: link '{valor}' escapa do diretório site/")
                continue

            if not caminho_alvo.exists():
                erros.append(f"{rel_html}: asset/link interno inexistente: '{valor}'")
            else:
                ativos_locais.add(rel_alvo.as_posix())

    # 3. Verificação de url(...) em CSS para garantir caminhos relativos válidos
    for css_file in sorted(SITE_DIR.rglob("*.css")):
        conteudo = css_file.read_text(encoding="utf-8")
        for match in re.finditer(r"url\(\s*['\"]?([^)'\"]+)['\"]?\s*\)", conteudo):
            alvo = match.group(1).strip()
            if alvo.startswith(("data:", "http://", "https://")):
                continue
            if alvo.startswith("/"):
                erros.append(
                    f"{css_file.relative_to(SITE_DIR)}: url absoluta '{alvo}' quebra sob {BASE_PREFIX}/"
                )
                continue
            caminho_alvo = (css_file.parent / alvo).resolve()
            if not caminho_alvo.exists():
                erros.append(f"{css_file.relative_to(SITE_DIR)}: recurso CSS ausente: '{alvo}'")

    if erros:
        return erros

    # 4. Simulação HTTP em 127.0.0.1 montando site/ em /orq/
    handler_cls = make_prefix_handler(SITE_DIR, BASE_PREFIX)
    socketserver.TCPServer.allow_reuse_address = True
    with socketserver.TCPServer(("127.0.0.1", 0), handler_cls) as httpd:
        porta = httpd.server_address[1]
        thread = threading.Thread(target=httpd.serve_forever, daemon=True)
        thread.start()
        try:
            urls_teste = [f"{BASE_PREFIX}/"] + [
                f"{BASE_PREFIX}/{ativo}" for ativo in sorted(ativos_locais)
            ]
            for rota in urls_teste:
                url = f"http://127.0.0.1:{porta}{rota}"
                try:
                    with urllib.request.urlopen(url, timeout=5) as resp:
                        body = resp.read()
                        if resp.status != 200 or len(body) == 0:
                            erros.append(f"HTTP {resp.status} ou corpo vazio em {rota}")
                except urllib.error.URLError as exc:
                    erros.append(f"falha HTTP em {rota}: {exc}")
        finally:
            httpd.shutdown()
            thread.join(timeout=5)

    return erros


def main() -> int:
    erros = validar()
    if erros:
        print("Validação do site falhou:", file=sys.stderr)
        for erro in erros:
            print(f" - {erro}", file=sys.stderr)
        return 1
    print(f"Validação do site OK ({SITE_DIR.relative_to(ROOT)}/ sob {BASE_PREFIX}/).")
    return 0


if __name__ == "__main__":
    raise SystemExit(main())
