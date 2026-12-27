// Comportamento da Central web, integrado ao htmx e aos templates do servidor.
// 1) Abre os <details> ancestrais de location.hash (na carga e em hashchange) e rola até o alvo.
// 2) Faixa de abas: no celular rola a aba ativa para a vista (no espaço que a aba Pendências, presa à
//    direita, deixa livre) e marca data-esq/data-dir; as abas da spec (.spec-abas ul), que rolam em
//    qualquer largura e também chegam por htmx, ganham as mesmas marcas; no desktop
//    (quebra em linhas) conta quantas linhas visuais a barra ocupa e marca data-linhas em .abas
//    para ajustar scroll-margin-top das âncoras e o topo sticky da coluna lateral.
// 3) Envios de resposta: o hx-sync "queue all" do formulário guarda os pedidos presos ao elemento
//    original, e o htmx descarta o pedido que sai da fila com o elemento já fora da página. Por
//    isso, enquanto há envio em voo ou na fila, a página não troca o fragmento (filtro) nem
//    restaura o histórico (Voltar): os dois esperam o último envio terminar, e a página diz isso
//    (#espera, aria-busy). Cada formulário envia uma vez só e leva o que estava escolhido no
//    clique. Sair da página de vez (beforeunload) pede confirmação.
// 4) Envio que não chega ao servidor (rede caiu, aborto, timeout do formulário): o htmx só dá o
//    evento, então o .erro do próprio formulário diz que não foi possível confirmar o envio; o texto fica
//    e o formulário está solto para reenviar. Erro 4xx/5xx já chega pelo HX-Retarget, sem aviso aqui.
// 5) Pendência em edição: o /vivo (oob) não troca nem remove a pendência que tem formulário aberto
//    ou texto digitado. O item fica como está, marcado como desatualizado com um aviso dentro
//    dele e um selo no <summary> (visível com o item fechado); o que mudou (respondida, resolvida)
//    é aplicado quando a pessoa fecha o item sem texto digitado, pedindo um /vivo na hora (evento
//    vivo-agora), ou quando envia a resposta. A opção marcada sem texto não retém item fechado.
//    "Nenhuma pendência." acompanha a lista, com o item retido contando como item.
// 6) Copiar: o botão [data-copiar="<id>"] vem escondido do servidor e só aparece quando o navegador
//    tem área de transferência (contexto seguro). O clique copia o texto do elemento de id dado e
//    diz o resultado no botão e no role="status" ao lado; sem permissão, pede a cópia à mão.
// 7) Consultas manuais, histórico e atualização do diário: ver consultas().
(function () {
  'use strict';
  function copiar() {
    var TEMPO = 2500;
    function preparar(raiz) {
      if (!navigator.clipboard || !navigator.clipboard.writeText) return;
      (raiz || document).querySelectorAll('button[data-copiar][hidden]').forEach(function (b) { b.hidden = false; });
    }
    function dizer(b, texto, falhou) {
      var est = b.parentElement && b.parentElement.querySelector('.copiar-estado');
      if (!est) return;
      est.textContent = texto;
      est.toggleAttribute('data-falhou', !!falhou);
      clearTimeout(b._copiar);
      b._copiar = setTimeout(function () { est.textContent = ''; est.removeAttribute('data-falhou'); }, falhou ? 4 * TEMPO : TEMPO);
    }
    document.addEventListener('click', function (e) {
      var b = e.target && e.target.closest && e.target.closest('button[data-copiar]');
      if (!b) return;
      var alvo = document.getElementById(b.getAttribute('data-copiar'));
      if (!alvo) return;
      navigator.clipboard.writeText(alvo.textContent).then(
        function () { dizer(b, 'Copiado.'); },
        function () { dizer(b, 'Não foi possível copiar. Selecione o texto e copie à mão.', true); }
      );
    });
    document.addEventListener('htmx:afterSettle', function (e) { preparar(e.target && e.target.querySelectorAll ? e.target : document); });
    document.addEventListener('DOMContentLoaded', function () { preparar(); });
  }
  function abrirAlvo() {
    var id;
    try { id = decodeURIComponent(location.hash.slice(1)); } catch (e) { return; }
    var el = id && document.getElementById(id);
    if (!el) return;
    for (var n = el; n; n = n.parentElement) if (n.tagName === 'DETAILS') n.open = true;
    el.scrollIntoView({ block: 'start' });
  }
  let soltarAbas;
  function abas() {
    soltarAbas?.();
    var nav = document.querySelector('.abas');
    var faixa = nav && nav.querySelector('.abas-in');
    if (!faixa) return;
    function marcar() {
      var rola = faixa.scrollWidth > faixa.clientWidth + 1;
      faixa.toggleAttribute('data-esq', rola && faixa.scrollLeft > 1);
      faixa.toggleAttribute('data-dir', rola && faixa.scrollLeft < faixa.scrollWidth - faixa.clientWidth - 1);
      var itens = faixa.querySelectorAll('li');
      var linhas = 0, ultimoTop = -Infinity;
      itens.forEach(function (li) {
        var top = li.getBoundingClientRect().top;
        if (top - ultimoTop > 4) { linhas++; ultimoTop = top; }
      });
      if (linhas >= 2) nav.setAttribute('data-linhas', String(Math.min(linhas, 4)));
      else nav.removeAttribute('data-linhas');
    }
    var atual = faixa.querySelector('a[aria-current="page"]');
    var fim = faixa.querySelector('.abas-fim');
    var manual = false;
    var ultimoAlvo = null;
    function centrar() {
      var presa = fim && getComputedStyle(fim).position === 'sticky' ? fim.getBoundingClientRect().width : 0;
      // A aba Pendências (ou Ondas) presa já está inteira à vista: com ela ativa a faixa fica onde está, com Todos à esquerda.
      if (atual && faixa.scrollWidth > faixa.clientWidth + 1 && !(presa && fim.contains(atual))) {
        var f = faixa.getBoundingClientRect(), a = atual.getBoundingClientRect();
        faixa.scrollLeft += a.left - f.left - Math.max(0, (f.width - presa - a.width) / 2);
        ultimoAlvo = faixa.scrollLeft;
      }
    }
    centrar();
    ['pointerdown', 'touchstart', 'wheel', 'keydown'].forEach(function (ev) {
      faixa.addEventListener(ev, function () { manual = true; }, { passive: true });
    });
    faixa.addEventListener('scroll', function () {
      if (ultimoAlvo !== null && Math.abs(faixa.scrollLeft - ultimoAlvo) > 2) manual = true;
      marcar();
    }, { passive: true });
    window.addEventListener('resize', marcar);
    soltarAbas = () => window.removeEventListener('resize', marcar);
    if (document.fonts && document.fonts.ready) {
      document.fonts.ready.then(function () {
        if (!manual) centrar();
        marcar();
      });
    }
    marcar();
  }
  // Abas da spec: uma linha que rola. Marca as bordas com conteúdo escondido e põe a aba atual na vista.
  function abasDaSpec(raiz) {
    (raiz || document).querySelectorAll('.spec-abas ul:not([data-rola])').forEach(function (ul) {
      ul.setAttribute('data-rola', '');
      function marcar() {
        // O painel sai da página numa troca do htmx: o ouvinte do resize sai junto.
        if (!ul.isConnected) { window.removeEventListener('resize', marcar); return; }
        var rola = ul.scrollWidth > ul.clientWidth + 1;
        ul.toggleAttribute('data-esq', rola && ul.scrollLeft > 1);
        ul.toggleAttribute('data-dir', rola && ul.scrollLeft < ul.scrollWidth - ul.clientWidth - 1);
      }
      var atual = ul.querySelector('a[aria-current="page"]');
      if (atual && ul.scrollWidth > ul.clientWidth + 1) {
        var f = ul.getBoundingClientRect(), a = atual.getBoundingClientRect();
        ul.scrollLeft += a.left - f.left - Math.max(0, (f.width - a.width) / 2);
      }
      ul.addEventListener('scroll', marcar, { passive: true });
      window.addEventListener('resize', marcar);
      if (document.fonts && document.fonts.ready) document.fonts.ready.then(marcar);
      marcar();
    });
  }
  // Formulários de resposta com envio ainda não terminado. Fora de #pend-atuais-sec (Histórico,
  // Central/US e mensagens), o controle segue por formulário conectado ao htmx. Em Atuais
  // (#pend-atuais-sec, R5), cada submit captura um snapshot imutável dos campos e entra numa fila
  // serial despachada por um emissor estável fora da seção OOB, garantindo que a troca da seção
  // nunca descarte envios enfileirados nem trave a navegação.
  function envios() {
    var abertos = new Set(), esperas = [], fixos = new WeakMap(), ouvintesEnvio = [];
    var filaAtuais = [], emVooAtuais = null, hostAtuais = null;
    var AVISO = 'Aguardando o envio das respostas…';
    var FALHA = 'Não foi possível confirmar o envio. Confira se a resposta já aparece como respondida antes de enviar de novo. O texto continua aqui.';
    var FALHA_MSG = 'Não foi possível confirmar o envio. Confira se a mensagem já aparece na lista antes de enviar de novo. O texto continua aqui.';
    var PREFIXO_TENTATIVA = 'orq:tentativa:';

    function chaveTentativa(href) { return PREFIXO_TENTATIVA + href; }
    function salvarTentativa(href, campos, motivo) {
      try { sessionStorage.setItem(chaveTentativa(href), JSON.stringify({ campos: campos, motivo: motivo })); } catch (_) {}
    }
    function limparTentativa(href) {
      if (!href) return;
      try { sessionStorage.removeItem(chaveTentativa(href)); } catch (_) {}
    }
    function limparAlertaFila(href) {
      if (!href) return;
      var cont = document.getElementById('pend-aviso');
      if (!cont) return;
      cont.querySelectorAll('[data-erro-fila]').forEach(function (el) {
        if (el.getAttribute('data-erro-fila') === href) el.remove();
      });
    }
    function derivarChave(href) {
      var m = /^\/p\/[^/]+\/(\d+)\/(\d+)$/.exec(href || '');
      return m ? 'TG-' + m[1] + '#P' + m[2] : (href || 'pendência');
    }
    function textoDeRespostaHTML(html) {
      try {
        var doc = new DOMParser().parseFromString(html || '', 'text/html');
        return (doc.body && doc.body.textContent ? doc.body.textContent : '').trim();
      } catch (_) { return ''; }
    }
    function mostrarAlertaFila(item, motivo) {
      var cont = document.getElementById('pend-aviso');
      if (!cont) return;
      limparAlertaFila(item.pendHref);
      var box = document.createElement('p');
      box.className = 'aviso erro';
      box.setAttribute('data-erro-fila', item.pendHref);
      box.appendChild(document.createTextNode(item.pendChave + ': ' + (motivo || 'não foi possível gravar a resposta') + ' '));
      var a = document.createElement('a');
      a.href = item.pendHref;
      a.setAttribute('data-nativa', '');
      a.textContent = 'Abrir pendência para revisar';
      box.appendChild(a);
      cont.appendChild(box);
    }
    function restaurarTentativa(raiz) {
      var escopo = raiz || document;
      // Limpa tentativa de pendências que o servidor já renderizou como respondidas ou resolvidas.
      escopo.querySelectorAll('.resp-linha').forEach(function (rl) {
        var det = rl.closest && rl.closest('details.pend');
        var href = '';
        if (det && det.getAttribute('hx-get')) {
          href = det.getAttribute('hx-get').replace(/\/corpo(\?.*)?$/, '');
        } else {
          var lk = escopo.querySelector('a.link-direto[href^="/p/"]');
          if (lk) href = lk.getAttribute('href') || '';
        }
        if (href) limparTentativa(href);
      });
      // Menor 1 R7: página individual já Resolvida (sem .resp-linha nem formulário) limpa tentativa da sessão.
      if (escopo.querySelector && escopo.querySelector('[data-pend-estado="resolvida"]') && /^\/p\/[^/]+\/\d+\/\d+$/.test(location.pathname)) {
        limparTentativa(location.pathname);
      }
      escopo.querySelectorAll('form.resposta').forEach(function (f) {
        var acao = f.getAttribute('action') || f.getAttribute('hx-post') || '';
        var href = acao.replace(/\/responder$/, '');
        if (!href) return;
        var bruto = null;
        try { bruto = sessionStorage.getItem(chaveTentativa(href)); } catch (_) { return; }
        if (!bruto) return;
        var dados = null;
        try { dados = JSON.parse(bruto); } catch (_) { limparTentativa(href); return; }
        if (!dados || !dados.campos) { limparTentativa(href); return; }
        var aplicou = false;
        var ehLote = !!f.querySelector('input[name="lote"]');
        if (ehLote) {
          var algumPendente = false;
          f.querySelectorAll('fieldset[data-item]').forEach(function (fs) {
            var cod = fs.getAttribute('data-item');
            if (!cod) return;
            var ver = fs.querySelector('input[name="ver_' + cod + '"]');
            // Nunca sobrescreve item já respondido no servidor (ver > 0 ou radio defaultChecked).
            if (ver && ver.value && ver.value !== '0') return;
            if ([...fs.querySelectorAll('input[type="radio"]')].some(function (r) { return r.defaultChecked; })) return;
            algumPendente = true;
            var valOp = dados.campos['item_' + cod];
            if (valOp) {
              var r = fs.querySelector('input[type="radio"][name="item_' + cod + '"][value="' + valOp + '"]');
              if (r && !r.checked) { r.checked = true; aplicou = true; }
            }
            var valTxt = dados.campos['texto_' + cod];
            if (valTxt) {
              var inp = fs.querySelector('input[name="texto_' + cod + '"]');
              if (inp && inp.defaultValue.trim() === '' && !inp.value) { inp.value = valTxt; aplicou = true; }
            }
          });
          if (!algumPendente) limparTentativa(href);
        } else {
          var jaTemOpcao = [...f.querySelectorAll('input[type="radio"][name="opcao"]')].some(function (r) { return r.defaultChecked; });
          var ta = f.querySelector('textarea[name="texto"]');
          var jaTemTexto = !!(ta && ta.defaultValue.trim() !== '');
          // Nunca sobrescreve resposta já renderizada pelo servidor (ex.: Trocar a resposta após 303).
          if (jaTemOpcao || jaTemTexto) {
            limparTentativa(href);
            return;
          }
          if (dados.campos.opcao) {
            var ro = f.querySelector('input[type="radio"][name="opcao"][value="' + dados.campos.opcao + '"]');
            if (ro && !ro.checked) { ro.checked = true; aplicou = true; }
          }
          if (dados.campos.texto && ta && ta.value === '') {
            ta.value = dados.campos.texto;
            aplicou = true;
          }
        }
        if (aplicou && !f.querySelector('[data-aviso-tentativa]')) {
          var av = document.createElement('p');
          av.className = 'aviso';
          av.setAttribute('role', 'status');
          av.setAttribute('data-aviso-tentativa', '');
          av.textContent = 'Estes dados vêm da sua tentativa não gravada (' + (dados.motivo || 'conflito') + '); revise e envie novamente.';
          f.insertBefore(av, f.firstChild);
        }
      });
    }
    function garantirHost() {
      if (hostAtuais && hostAtuais.isConnected) return hostAtuais;
      hostAtuais = document.getElementById('pend-fila-host');
      if (!hostAtuais) {
        hostAtuais = document.createElement('form');
        hostAtuais.id = 'pend-fila-host';
        hostAtuais.hidden = true;
        var errSlot = document.createElement('div');
        errSlot.className = 'erro';
        hostAtuais.appendChild(errSlot);
        document.body.appendChild(hostAtuais);
      }
      return hostAtuais;
    }
    function pendentes() {
      abertos.forEach(function (f) { if (!f.isConnected) abertos.delete(f); });
      return abertos.size + (emVooAtuais ? 1 : 0) + filaAtuais.length;
    }
    function indicar(on) {
      var av = document.getElementById('espera'), pr = document.getElementById('principal');
      if (av) av.textContent = on ? AVISO : '';
      if (pr) { if (on) pr.setAttribute('aria-busy', 'true'); else pr.removeAttribute('aria-busy'); }
    }
    function liberar() {
      if (pendentes()) return;
      var fila = esperas;
      esperas = [];
      indicar(false);
      fila.forEach(function (f) { f(); });
    }
    function espera(chave, f) {
      esperas = esperas.filter(function (e) { return e.chave !== chave; });
      esperas.push(Object.assign(f, { chave: chave }));
      indicar(true);
    }
    function deResposta(el) { return el && el.closest && el.closest('form.resposta[hx-post], form.msg-form[hx-post]'); }
    function emAtuais(f) { return !!(f && f.matches && f.matches('form.resposta[hx-post]') && f.closest && f.closest('#pend-atuais-sec')); }
    // O que a pessoa escolheu ao clicar em Enviar é o que vai ao servidor.
    // Fora de Atuais, lotes são coletados pelo htmx na hora da fila: capturamos o snapshot completo
    // de FormData no submit (sem desabilitar os campos) e o aplicamos no configRequest (Sério 1 R7).
    function fixar(f, ehAtuais) {
      var ehLote = !!f.querySelector('input[name="lote"]');
      if (!ehLote) {
        var o = f.querySelector('input[name="opcao"]:checked'), t = f.querySelector('textarea[name="texto"]');
        fixos.set(f, { lote: false, opcao: o ? o.value : null, texto: t ? t.value : '' });
        if (t) t.readOnly = true;
        f.querySelectorAll('input[name="opcao"]').forEach(function (r) { r.disabled = true; });
      } else if (ehAtuais) {
        f.querySelectorAll('input[type="text"]').forEach(function (inp) { inp.readOnly = true; });
        f.querySelectorAll('input[type="radio"]').forEach(function (r) { r.disabled = true; });
      } else {
        fixos.set(f, { lote: true, campos: capturarCampos(f) });
      }
      var b = f.querySelector('button[type="submit"]');
      if (b) b.disabled = true;
      f.setAttribute('aria-busy', 'true');
    }
    function soltar(f) {
      if (!f) return;
      fixos.delete(f);
      var t = f.querySelector('textarea[name="texto"]');
      if (t) t.readOnly = false;
      f.querySelectorAll('input[type="text"]').forEach(function (inp) { inp.readOnly = false; });
      f.querySelectorAll('input[type="radio"]').forEach(function (r) { r.disabled = false; });
      var b = f.querySelector('button[type="submit"]');
      if (b) b.disabled = false;
      f.removeAttribute('aria-busy');
    }
    function encerrar(f) {
      if (f && abertos.delete(f)) { soltar(f); liberar(); }
    }
    function capturarCampos(f) {
      var campos = {};
      var fd = new FormData(f);
      fd.forEach(function (v, k) {
        if (k === 'comp') return;
        campos[k] = typeof v === 'string' ? v : '';
      });
      return campos;
    }
    function timeoutDe(f) {
      try {
        var raw = f.getAttribute('hx-request');
        if (raw) {
          var cfg = JSON.parse(raw);
          if (cfg && typeof cfg.timeout === 'number' && cfg.timeout > 0) return cfg.timeout;
        }
      } catch (_) {}
      return 20000;
    }
    function formJaNaFilaAtuais(f) {
      if (emVooAtuais && emVooAtuais.form === f) return true;
      return filaAtuais.some(function (it) { return it.form === f; });
    }
    function concluirAtuais(item, ok, status, respHTML, erroRede) {
      if (emVooAtuais !== item) return;
      emVooAtuais = null;
      soltar(item.form);
      if (ok) {
        limparTentativa(item.pendHref);
        limparAlertaFila(item.pendHref);
      } else if (erroRede) {
        // Sério 2 R6: sempre salva tentativa e exibe alerta persistente em #pend-aviso,
        // mesmo quando o formulário ainda está conectado no instante da falha.
        salvarTentativa(item.pendHref, item.campos, 'falha de conexão ou tempo esgotado');
        mostrarAlertaFila(item, FALHA);
        if (item.form && item.form.isConnected) {
          var erro = item.form.querySelector('.erro');
          if (erro) {
            var p = document.createElement('p');
            p.textContent = FALHA;
            erro.replaceChildren(p);
          }
        }
      } else if (status >= 400) {
        var msg = textoDeRespostaHTML(respHTML) || ('Erro HTTP ' + status);
        salvarTentativa(item.pendHref, item.campos, msg);
        mostrarAlertaFila(item, msg);
        if (item.form && item.form.isConnected) {
          var erroEl = item.form.querySelector('.erro');
          if (erroEl) {
            var pErr = document.createElement('p');
            pErr.textContent = msg;
            erroEl.replaceChildren(pErr);
          }
        }
      }
      if (filaAtuais.length > 0) setTimeout(processarFilaAtuais, 0);
      else liberar();
    }
    function processarFilaAtuais() {
      if (emVooAtuais || filaAtuais.length === 0) return;
      if (!window.htmx || typeof window.htmx.ajax !== 'function') {
        var perdido = filaAtuais.shift();
        soltar(perdido.form);
        liberar();
        return;
      }
      var item = filaAtuais.shift();
      emVooAtuais = item;
      var host = garantirHost();
      host.setAttribute('hx-request', JSON.stringify({ timeout: item.timeout }));
      var valores = Object.assign({}, item.campos);
      var compEl = document.getElementById('comp');
      if (compEl && compEl.value) valores.comp = compEl.value;
      try {
        var prom = window.htmx.ajax('POST', item.action, {
          source: host,
          target: host,
          swap: 'none',
          values: valores,
          headers: { 'X-Orq-Fila-Atuais': '1' }
        });
        if (prom && typeof prom.catch === 'function') {
          prom.catch(function () {}).finally(function () {
            if (emVooAtuais === item) concluirAtuais(item, false, 0, '', true);
          });
        }
      } catch (_) {
        concluirAtuais(item, false, 0, '', true);
      }
    }
    // Em captura, antes do htmx: o segundo envio do mesmo formulário (toque repetido) é ignorado.
    // Em Atuais (#pend-atuais-sec), intercepta o submit e enfileira o snapshot imutável no emissor estável.
    // Fora de Atuais (página individual nativa com 303, Histórico e US), limpa eventual tentativa antiga
    // em sessionStorage assim que a pessoa submete a revisão explícita (Sério 3 R6).
    document.addEventListener('submit', function (e) {
      var alvo = e.target;
      if (alvo && alvo.matches && alvo.matches('form.resposta') && !emAtuais(alvo)) {
        var hrefFora = (alvo.getAttribute('action') || alvo.getAttribute('hx-post') || '').replace(/\/responder$/, '');
        limparTentativa(hrefFora);
        limparAlertaFila(hrefFora);
      }
      var f = deResposta(alvo);
      if (!f) return;
      if (emAtuais(f)) {
        e.preventDefault();
        e.stopImmediatePropagation();
        if (formJaNaFilaAtuais(f)) return;
        if (typeof f.checkValidity === 'function' && !f.checkValidity()) {
          if (typeof f.reportValidity === 'function') f.reportValidity();
          return;
        }
        var acao = f.getAttribute('hx-post') || f.getAttribute('action') || '';
        if (!acao) return;
        // Menor 1 R6: invalida /vivo e consultas em voo também no caminho interceptado da fila.
        ouvintesEnvio.forEach(function (fn) { fn(f); });
        var erro = f.querySelector('.erro');
        if (erro) erro.replaceChildren();
        var campos = capturarCampos(f);
        var pendHref = acao.replace(/\/responder$/, '');
        fixar(f, true);
        filaAtuais.push({
          form: f,
          action: acao,
          pendHref: pendHref,
          pendChave: derivarChave(pendHref),
          timeout: timeoutDe(f),
          campos: campos
        });
        processarFilaAtuais();
        return;
      }
      if (abertos.has(f)) { e.preventDefault(); e.stopImmediatePropagation(); return; }
      abertos.add(f);
      var erro = f.querySelector('.erro');
      if (erro) erro.replaceChildren();
      fixar(f, false);
    }, true);
    document.addEventListener('htmx:beforeSwap', function (e) {
      if (hostAtuais && e.detail && e.detail.elt === hostAtuais && e.detail.xhr && e.detail.xhr.status >= 400) {
        e.detail.shouldSwap = false;
      }
    });
    document.addEventListener('htmx:configRequest', function (e) {
      var f = e.detail.elt;
      if (hostAtuais && f === hostAtuais) return;
      var s = fixos.get(f);
      if (!s) return;
      var params = e.detail.parameters;
      if (!params) return;
      if (s.lote) {
        var ehFD = typeof FormData !== 'undefined' && params instanceof FormData;
        var compAtual = ehFD ? params.get('comp') : params.comp;
        if (ehFD) {
          Array.from(params.keys()).forEach(function (k) { params.delete(k); });
          Object.keys(s.campos).forEach(function (k) { params.set(k, s.campos[k]); });
          if (compAtual !== null && compAtual !== undefined) params.set('comp', compAtual);
        } else {
          Object.keys(params).forEach(function (k) { delete params[k]; });
          Object.keys(s.campos).forEach(function (k) { params[k] = s.campos[k]; });
          if (compAtual !== null && compAtual !== undefined) params.comp = compAtual;
        }
        fixos.delete(f);
        return;
      }
      if (s.opcao === null) delete params.opcao; else params.opcao = s.opcao;
      params.texto = s.texto;
    });
    document.addEventListener('htmx:afterRequest', function (e) {
      if (hostAtuais && e.detail && e.detail.elt === hostAtuais) {
        var item = emVooAtuais;
        if (!item) return;
        var xhr = e.detail.xhr;
        var status = xhr ? xhr.status : 0;
        var ok = !!e.detail.successful && status >= 200 && status < 300;
        var erroRede = !ok && status === 0;
        concluirAtuais(item, ok, status, xhr ? xhr.responseText : '', erroRede);
        return;
      }
      var f = deResposta(e.detail.elt);
      if (f && f.matches('form.msg-form') && e.detail.successful) {
        var t = f.querySelector('textarea[name="texto"]');
        if (t) t.value = '';
      }
      encerrar(f);
      liberar();
    });
    // O htmx dispara htmx:afterRequest antes destes três: o formulário já está solto e a fila segue.
    function falhou(e) {
      if (hostAtuais && e.detail && e.detail.elt === hostAtuais) return;
      var f = deResposta(e.detail.elt), erro = f && f.isConnected && f.querySelector('.erro');
      if (!erro) return;
      var p = document.createElement('p');
      p.textContent = f.matches('form.msg-form') ? FALHA_MSG : FALHA;
      erro.replaceChildren(p);
    }
    ['htmx:sendError', 'htmx:timeout', 'htmx:sendAbort'].forEach(function (ev) { document.addEventListener(ev, falhou); });
    document.addEventListener('htmx:validation:halted', function (e) { encerrar(deResposta(e.detail.elt)); });
    document.addEventListener('htmx:afterSwap', function (e) {
      restaurarTentativa(e.target && e.target.querySelectorAll ? e.target : document);
    });
    document.addEventListener('DOMContentLoaded', function () { restaurarTentativa(document); });
    window.addEventListener('beforeunload', function (e) {
      if (!pendentes()) return;
      e.preventDefault();
      e.returnValue = '';
    });
    return { pendentes, espera, aoEnviar: function (fn) { ouvintesEnvio.push(fn); } };
  }
  // Item de pendência em edição: tem formulário e está aberto, ou tem texto digitado. A opção
  // marcada (rádio) conta só com o item aberto: fechado, refazer a escolha custa um clique e
  // reter por ela não tem saída (o rádio não se desmarca ao fechar), ao contrário do texto, que se
  // perde e por isso é protegido.
  function emEdicao(d) {
    if (!d.querySelector('form.resposta')) return false;
    if (d.open) return true;
    var t = d.querySelector('textarea');
    // Texto alterado e não vazio: o campo do "Trocar a resposta" já vem com a resposta anterior, e
    // apagá-lo por inteiro não deixa nada a proteger.
    return !!t && t.value !== t.defaultValue && t.value.trim() !== '';
  }
  var AVISO = {
    resolvida: 'Esta pendência foi resolvida depois que você a abriu e já não aceita resposta (enviar dará erro). O que você digitou continua aqui para você copiar; o item sai da lista quando você o fecha sem texto digitado.',
    respondida: 'Esta pendência foi respondida por outra pessoa depois que você a abriu. O que você digitou continua aqui; o item é atualizado quando você o fecha sem texto digitado ou envia a resposta (que troca a anterior).'
  };
  // Marca o item retido de forma visível mesmo fechado: um selo no <summary> e o aviso no corpo.
  function marcarRetido(d, estado) {
    d.setAttribute('data-desatualizada', estado);
    var sum = d.querySelector(':scope > summary'), corpo = d.querySelector('.pend-corpo');
    if (sum) {
      var alvo = sum.querySelector('.pend-estado') || sum;
      var m = alvo.querySelector('[data-marca-desatualizada]');
      if (!m) {
        m = document.createElement('span');
        m.className = 'selo selo-aviso';
        m.setAttribute('data-marca-desatualizada', '');
        alvo.insertBefore(m, alvo.firstChild);
      }
      m.textContent = 'mudou: ' + estado;
      m.title = 'Esta pendência mudou depois que você a abriu; o que você digitou foi mantido.';
    }
    if (corpo) {
      var av = corpo.querySelector('[data-aviso-desatualizada]');
      if (!av) {
        av = document.createElement('p');
        av.className = 'aviso';
        av.setAttribute('role', 'status');
        av.setAttribute('data-aviso-desatualizada', '');
        corpo.insertBefore(av, corpo.firstChild);
      }
      av.textContent = AVISO[estado] || AVISO.respondida;
    }
  }
  // "Nenhuma pendência." só aparece com a lista da US sem item (o retido ainda é item).
  function sincronizarVazio() {
    document.querySelectorAll('p[id$="-vazio"]').forEach(function (p) {
      var lista = document.getElementById(p.id.slice(0, -'-vazio'.length) + '-pend');
      if (lista) p.hidden = !!lista.querySelector('details.pend');
    });
  }
  function retencao() {
    document.addEventListener('htmx:oobBeforeSwap', function (e) {
      var d = e.detail && e.detail.target;
      if (!d || !d.matches || !d.matches('details.pend') || !emEdicao(d)) return;
      // Em Atuais (#pend-atuais-sec), a preservação ocorre por transplante de nó vivo (A1), sem veto.
      if (d.closest && d.closest('#pend-atuais-sec')) return;
      e.detail.shouldSwap = false;
      var novo = e.detail.fragment && e.detail.fragment.querySelector && e.detail.fragment.querySelector('details.pend');
      marcarRetido(d, (novo && novo.getAttribute('data-estado')) || 'resolvida');
    });
    document.addEventListener('htmx:afterRequest', function (e) {
      if (e.target && e.target.id === 'vivo') sincronizarVazio();
    });
    // Fechar o item retido, sem texto digitado, aplica a mudança na hora.
    document.addEventListener('toggle', function (e) {
      var d = e.target;
      if (!d || !d.matches || !d.matches('details.pend[data-desatualizada]') || d.open || emEdicao(d)) return;
      var v = document.getElementById('vivo');
      if (v && window.htmx) window.htmx.trigger(v, 'vivo-agora');
    }, true);
  }
  // Redesenho A1: calcula a composição real do DOM da aba Pendências no formato exato de
  // Pendencias.Composicao() em Go ("a:<aba>;p:<pagina>;i:<id>:<estado>:<versao>,...").
  function composicaoPendenciasDoDom() {
    var cont = document.getElementById('pend-conteudo');
    if (!cont) return null;
    var aba = cont.getAttribute('data-aba') === 'historico' ? 'historico' : 'atuais';
    var sec = aba === 'atuais' ? document.getElementById('pend-atuais-sec') : cont;
    var pag = (sec && sec.getAttribute('data-pagina')) || cont.getAttribute('data-pagina') || '1';
    var lista = document.getElementById(aba === 'historico' ? 'lista-hist' : 'lista-esp');
    var itens = [];
    if (lista) {
      lista.querySelectorAll(':scope > details.pend').forEach(function (d) {
        if (!d.id) return;
        itens.push(d.id + ':' + (d.getAttribute('data-estado') || '') + ':' + (d.getAttribute('data-versao') || '0'));
      });
    }
    return 'a:' + aba + ';p:' + pag + ';i:' + itens.join(',');
  }
  window.orqComposicaoPendencias = composicaoPendenciasDoDom;
  // Redesenho A1: no OOB da seção #pend-atuais-sec, transplanta nós vivos existentes de mesmo
  // id, data-versao e data-estado para o fragmento do servidor (preservando estado aberto, edição
  // local e foco sem veto nem duplicação), e envia no /vivo a composição real do DOM.
  function pendenciasA1() {
    var focoPendente = null;
    document.addEventListener('htmx:oobBeforeSwap', function (e) {
      var alvo = e.detail && e.detail.target;
      if (!alvo || alvo.id !== 'pend-atuais-sec' || !e.detail.fragment) return;
      var atuais = new Map();
      alvo.querySelectorAll('#lista-esp > details.pend').forEach(function (d) {
        if (d.id) atuais.set(d.id, d);
      });
      var ativo = document.activeElement;
      var focoInfo = null;
      if (ativo && alvo.contains(ativo)) {
        focoInfo = { el: ativo, start: typeof ativo.selectionStart === 'number' ? ativo.selectionStart : null, end: typeof ativo.selectionEnd === 'number' ? ativo.selectionEnd : null };
      }
      var transplantouFoco = false;
      e.detail.fragment.querySelectorAll('#lista-esp > details.pend').forEach(function (novo) {
        var antigo = novo.id && atuais.get(novo.id);
        if (!antigo) return;
        if (antigo.getAttribute('data-versao') !== novo.getAttribute('data-versao')) return;
        if (antigo.getAttribute('data-estado') !== novo.getAttribute('data-estado')) return;
        if (focoInfo && antigo.contains(focoInfo.el)) transplantouFoco = true;
        novo.replaceWith(antigo);
      });
      focoPendente = transplantouFoco ? focoInfo : null;
    });
    document.addEventListener('htmx:oobAfterSwap', function () {
      if (!focoPendente) return;
      var f = focoPendente;
      focoPendente = null;
      if (f.el && f.el.isConnected && typeof f.el.focus === 'function') {
        f.el.focus({ preventScroll: true });
        if (f.start !== null && f.end !== null && typeof f.el.setSelectionRange === 'function') {
          try { f.el.setSelectionRange(f.start, f.end); } catch (_) {}
        }
      }
    });
    document.addEventListener('htmx:configRequest', function (e) {
      var elt = e.detail && e.detail.elt;
      if (!elt || elt.id !== 'vivo') return;
      var comp = composicaoPendenciasDoDom();
      if (comp === null) return;
      var params = e.detail.parameters;
      if (!params) return;
      if (typeof FormData !== 'undefined' && params instanceof FormData) params.set('comp', comp);
      else params.comp = comp;
    });
  }
  // Páginas e filtros concorrem pela vista. Cada corpo de pendência tem sua
  // própria vaga. A identidade do objeto distingue até duas leituras da mesma URL.
  function consultas(fila) {
    const principal = document.getElementById('principal');
    if ((!principal?.dataset.recorte && !principal?.querySelector('form[action="/ondas"]')) || !window.htmx || !window.AbortController) return;
    const aviso = document.getElementById('consulta');
    const ativas = new Map();
    const posicoes = new Map();
    let atual = location.href;
    let posHist = Number.isInteger(history.state?.orqIdx) ? history.state.orqIdx : 0;
    let navegadorIdx = posHist;
    let restauracao = null;
    let ultimoPopIdx = null;
    let descartarVoltar;
    let ordemNavegacao = 0;
    let pendenteUrl = '';
    const gravarHist = (idx, url = location.href) => {
      history.replaceState({ ...(history.state || {}), htmx: true, orqIdx: idx }, '', url);
    };
    const marcarHist = () => {
      if (!Number.isInteger(history.state?.orqIdx)) gravarHist(posHist);
    };
    const concluirRestauracao = idx => {
      if (!restauracao) return;
      const r = restauracao;
      restauracao = null;
      clearTimeout(r.tempo);
      navegadorIdx = Number.isInteger(idx) ? idx : posHist;
      r.resolver();
    };
    const restaurarPosicao = () => {
      if (restauracao) return restauracao.promessa;
      if (navegadorIdx === posHist || !Number.isInteger(navegadorIdx)) {
        if (location.href !== atual) gravarHist(posHist, atual);
        navegadorIdx = posHist;
        return Promise.resolve();
      }
      const delta = posHist - navegadorIdx;
      let resolver;
      const promessa = new Promise(resolve => { resolver = resolve; });
      const tempo = setTimeout(() => {
        if (!restauracao || restauracao.promessa !== promessa) return;
        if (location.href !== atual) gravarHist(posHist, atual);
        concluirRestauracao(posHist);
      }, 300);
      restauracao = { alvoIdx: posHist, resolver, promessa, tempo };
      history.go(delta);
      return promessa;
    };
    const sincronizarFragmentoNativo = () => {
      if (restauracao || ativas.get(principal)?.voltar || history.state?.htmx) return;
      if (!mesmaVista(location.href, atual) || location.href === atual) return;
      posHist++;
      navegadorIdx = posHist;
      atual = location.href;
      gravarHist(posHist, atual);
    };
    marcarHist();
    document.addEventListener('DOMContentLoaded', marcarHist);
    window.addEventListener('popstate', e => {
      ultimoPopIdx = Number.isInteger(e.state?.orqIdx) ? e.state.orqIdx : null;
      navegadorIdx = ultimoPopIdx;
      if (!e.state) sincronizarFragmentoNativo();
    });
    let geracao = 0;
    let edicao = 0;
    let diario;
    const prazo = 20000;
    const rota = /^\/(?:projeto\/[^/]+|pendencias|historico|ondas|onda\/\d+|p\/[^/]+\/\d+\/(?:spec|\d+))?$/;
    const mesmaVista = (a, b) => a.split('#')[0] === b.split('#')[0];
    const vigente = c => ativas.get(c.chave) === c;
    const regiao = () => principal.firstElementChild;

    function limpar(no) {
      while (no.lastChild !== no.firstElementChild) no.lastChild.remove();
      no.classList.remove('concluida');
      no.firstElementChild.textContent = '';
    }
    // Ao acionar uma aba fixa com a lista rolada, a faixa em fluxo
    // pode ficar acima da janela. Guarde a posição para cancelar ou voltar,
    // mas respeite qualquer rolagem feita pela pessoa durante a espera.
    function revelar(c) {
      if (c.aviso !== aviso) return;
      const topo = document.querySelector('.abas')?.getBoundingClientRect().bottom || 0;
      if (aviso.getBoundingClientRect().top >= topo - 1) return;
      c.antes = scrollY;
      scrollBy(0, aviso.getBoundingClientRect().top - topo);
      c.depois = scrollY;
    }
    function posicao(c) {
      return scrollY === c.depois ? c.antes : scrollY;
    }
    function botao(no, nome, acao) {
      const b = document.createElement('button');
      b.type = 'button';
      b.textContent = nome;
      b.addEventListener('click', acao);
      no.append(' ', b);
    }
    function concluir(c, sucesso = false) {
      if (!vigente(c)) return;
      ativas.delete(c.chave);
      clearTimeout(c.demora);
      clearTimeout(c.limite);
      c.alvo.removeAttribute('aria-busy');
      const y = posicao(c);
      limpar(c.aviso);
      if (!sucesso && c.antes !== undefined) scrollTo(scrollX, y);
      if (sucesso && c.anunciada) {
        c.aviso.classList.add('concluida');
        c.aviso.firstElementChild.textContent = 'Consulta concluída.';
      }
    }
    function cancelar(c, explicito = false) {
      if (!vigente(c)) return;
      concluir(c);
      c.abortar?.();
      if (c.voltar && (navegadorIdx !== posHist || location.href !== atual)) {
        c.restaurado = true;
        restaurarPosicao();
      }
      if (explicito) {
        c.restaurar?.();
        c.origem?.focus({ preventScroll: true });
        if (c.chave === principal) {
          c.aviso.classList.add('concluida');
          c.aviso.firstElementChild.textContent = 'Consulta interrompida.';
        } else erro(c, 'Consulta interrompida.');
      }
    }
    function iniciar(c) {
      const anterior = ativas.get(c.chave);
      if (anterior) {
        if (c.chave === principal) anterior.voltar = false;
        cancelar(anterior);
        if (c.url) anterior.restaurar?.();
      }
      ativas.set(c.chave, c);
      limpar(c.aviso);
      if (c.fundo) return;
      c.alvo.setAttribute('aria-busy', 'true');
      c.demora = setTimeout(() => {
        if (!vigente(c)) return;
        c.anunciada = true;
        c.aviso.firstElementChild.textContent = c.nome + '…';
        botao(c.aviso, 'Interromper', () => cancelar(c, true));
        revelar(c);
      }, 200);
    }
    // O toggle once já foi consumido. Só a primeira carga de corpo
    // pode ser repetida ao reabrir, nunca uma ação de Trocar ou Cancelar.
    const reabrir = new WeakMap();
    document.addEventListener('toggle', e => {
      if (e.target.open) reabrir.get(e.target)?.();
    }, true);
    function erro(c, texto, status) {
      if (c.origem === c.chave) reabrir.set(c.chave, c.repetir);
      if (c.fundo || !c.aviso.isConnected) return;
      c.aviso.firstElementChild.textContent = texto;
      if (status === 401 || status === 409) {
        const a = document.createElement('a');
        a.href = c.url || atual;
        a.textContent = status === 401 ? 'Entrar novamente' : 'Recarregar página';
        c.aviso.append(' ', a);
      } else {
        botao(c.aviso, 'Tentar novamente', () => c.repetir());
      }
      botao(c.aviso, 'Fechar', () => {
        const y = posicao(c);
        limpar(c.aviso);
        if (c.antes !== undefined) scrollTo(scrollX, y);
      });
      revelar(c);
    }
    function falhar(c, status) {
      if (!vigente(c)) return;
      cancelar(c);
      c.restaurar?.();
      const mensagens = {
        0: 'Falha de conexão. Confira a rede.',
        400: 'Confira os filtros da consulta.',
        401: 'Sua sessão acabou.',
        404: 'Conteúdo não encontrado.',
        408: 'Tempo de espera esgotado.',
        409: 'A conta ou a versão da Central mudou.',
        503: 'A Central está indisponível.'
      };
      erro(c, mensagens[status] || 'Não foi possível carregar o conteúdo.', status);
    }
    document.addEventListener('keydown', e => {
      if (e.key !== 'Escape') return;
      const c = ativas.get(e.target.closest('.pend')) || ativas.get(principal);
      if (c && !c.fundo) cancelar(c, true);
    });

    // A confirmação só vale até a próxima edição. Nada é salvo em storage.
    const campos = 'form.resposta, form.msg-form';
    document.addEventListener('input', e => { if (e.target.closest(campos)) edicao++; });
    function alterado(f) {
      // Uma troca sem mudanças também pode ter falhado no servidor.
      if (f.querySelector('.erro')?.textContent.trim()) return true;
      return [...f.querySelectorAll('textarea,input[type=text],input[type=radio]')].some(x =>
        x.type === 'radio' ? x.checked !== x.defaultChecked : x.value !== x.defaultValue);
    }
    function proteger(c, pagina) {
      if (c.descartar === edicao) return true;
      for (const f of c.alvo.querySelectorAll(campos)) {
        if (!alterado(f)) continue;
        // Não copiar campos, versões nem texto. Na mesma vista o htmx mantém
        // o próprio nó, desde que o servidor ainda apresente a mesma versão.
        if (pagina && mesmaVista(c.url, atual)) {
          const item = f.closest('.pend');
          const novo = item && pagina.getElementById(item.id);
          if (novo && novo.dataset.estado === item.dataset.estado && novo.dataset.versao === item.dataset.versao) {
            novo.setAttribute('hx-preserve', 'true');
            continue;
          }
          if (f.matches('.msg-form')) {
            const outro = pagina.getElementById(f.closest('.onda-msgs').id)?.querySelector('.msg-form');
            if (outro?.getAttribute('action') === f.getAttribute('action')) {
              outro.id = f.id = f.closest('.onda-msgs').id + '-form';
              outro.setAttribute('hx-preserve', 'true');
              continue;
            }
          }
        }
        cancelar(c);
        c.restaurar?.();
        c.aviso.firstElementChild.textContent = 'Há uma edição não enviada.';
        botao(c.aviso, 'Continuar editando', () => {
          limpar(c.aviso);
          f.querySelector('textarea,input:not([type=hidden])')?.focus();
        });
        botao(c.aviso, 'Descartar e prosseguir', () => c.repetir(edicao));
        revelar(c);
        return false;
      }
      return true;
    }

    function invalidarFilhos() {
      geracao++;
      for (const c of ativas.values()) if (c.chave !== principal) cancelar(c);
    }
    function agendarDiario() {
      clearTimeout(diario);
      if (!principal.hasAttribute('data-recarregar')) return;
      diario = setTimeout(() => {
        if (!ativas.size && !restauracao && navegadorIdx === posHist && !aviso.querySelector('button, a') && !document.hidden) {
          navegar(atual, null, 'fundo');
        }
        agendarDiario();
      }, 30000);
    }
    function ativos(doc) {
      return [...doc.querySelectorAll('head script, head link[rel=stylesheet]')].map(n => n.src || n.href).join('|');
    }
    function aplicar(c, doc) {
      const foco = document.activeElement;
      const selecao = foco.matches('input[type=text],textarea') ? [foco.selectionStart, foco.selectionEnd] : null;
      const id = foco.id;
      const link = foco.closest('a')?.href;
      const mesma = mesmaVista(atual, c.url);
      const donoResumo = mesma && foco.matches('summary') && foco.closest('details[id], li[id]')?.id;
      const rolagem = [scrollX, posicao(c)];
      const faixa = document.querySelector('.abas-in')?.scrollLeft;
      const abertos = mesma ? [...principal.querySelectorAll('details[open]')].map(d => d.id || d.closest('li[id]')?.id).filter(Boolean) : [];
      posicoes.set(atual, rolagem);
      invalidarFilhos();
      if (c.voltar || mesma || c.normalizado) {
        if (c.voltar && Number.isInteger(c.destinoIdx)) posHist = c.destinoIdx;
        navegadorIdx = posHist;
        history.replaceState({ htmx: true, orqIdx: posHist }, '', c.url);
      } else {
        history.replaceState({ htmx: true, orqIdx: posHist }, '', atual);
        posHist++;
        navegadorIdx = posHist;
        history.pushState({ htmx: true, orqIdx: posHist }, '', c.url);
      }
      atual = location.href;
      document.title = doc.title;
      doc.getElementById('avisos-btn').replaceWith(document.getElementById('avisos-btn'));
      document.querySelector('.abas')?.remove();
      const nav = doc.querySelector('.abas');
      if (nav) aviso.before(nav);
      const novo = doc.getElementById('principal');
      principal.dataset.recorte = c.recorte;
      principal.toggleAttribute('data-recarregar', novo.hasAttribute('data-recarregar'));
      for (const seletor of ['.cab', '.rodape']) {
        document.querySelector(seletor).replaceWith(doc.querySelector(seletor));
      }
      htmx.swap(principal, novo.innerHTML, { swapStyle: 'innerHTML', settleDelay: 0 });
      marcarHist();
      abas();
      for (const chave of abertos) {
        const no = document.getElementById(chave);
        const detalhe = no?.matches('details') ? no : no?.querySelector('.d-bruto');
        if (detalhe) detalhe.open = true;
      }
      if (mesma && nav && faixa !== undefined) nav.querySelector('.abas-in').scrollLeft = faixa;
      if (foco.isConnected && selecao) {
        foco.focus({ preventScroll: true });
        foco.setSelectionRange(...selecao);
      } else if (!foco.isConnected || (!c.fundo && foco === document.body) || aviso.contains(foco)) {
        const dono = donoResumo && document.getElementById(donoResumo);
        const equivalente = (id && document.getElementById(id)) ||
          (dono && dono.querySelector(':scope > summary, .d-bruto > summary')) ||
          (link && [...document.links].find(a => a.href === link && a.getClientRects().length));
        const alvo = equivalente || (!c.fundo ? principal.querySelector('h1') : null);
        if (alvo?.matches('h1')) alvo.tabIndex = -1;
        alvo?.focus({ preventScroll: true });
      }
      if (mesma) scrollTo(...rolagem);
      else if (c.voltar && posicoes.has(atual)) scrollTo(...posicoes.get(atual));
      else if (location.hash) abrirAlvo();
      else scrollTo(0, 0);
      agendarDiario();
    }
    function rotulo(u) {
      if (mesmaVista(u.href, atual)) return 'Atualizando esta página';
      const [, tipo, valor] = u.pathname.split('/');
      if (tipo === 'ondas') {
        const projeto = u.searchParams.get('projeto');
        return projeto ? 'Listando ondas de ' + projeto : 'Listando histórico de ondas';
      }
      if (tipo === 'projeto') return 'Listando ondas de ' + valor;
      if (tipo === 'onda') {
        const pag = u.searchParams.get('pagina') || '';
        const ehDiario = u.searchParams.get('aba') === 'diario' || (!u.searchParams.has('aba') && /^[1-9]\d*$/.test(pag));
        if (ehDiario) return 'Abrindo diário da onda #' + valor + (pag ? ' · página ' + pag : '');
        return 'Abrindo onda #' + valor;
      }
      if (tipo === 'p') return u.pathname.endsWith('/spec') ? 'Abrindo especificação' : 'Abrindo pendência';
      if (tipo === 'historico') return 'Carregando histórico';
      if (tipo === 'pendencias') {
        return u.searchParams.get('aba') === 'historico' ? 'Carregando histórico de pendências' : 'Carregando pendências';
      }
      return 'Listando ondas';
    }
    async function navegar(url, origem, modo, descartar, destinoIdx = null) {
      const voltar = modo === 'voltar';
      const fundo = modo === 'fundo';
      if (fila.pendentes()) return fila.espera('vista', () => navegar(url, origem, modo, descartar, destinoIdx));
      if (fundo && (ativas.size || restauracao || navegadorIdx !== posHist)) return;
      const anterior = ativas.get(principal);
      if (!voltar && !fundo && (anterior?.url === url && !anterior.fundo || pendenteUrl === url)) return;
      const minhaOrdem = ++ordemNavegacao;
      if (!voltar && (anterior?.voltar || restauracao || navegadorIdx !== posHist)) {
        if (anterior) {
          anterior.voltar = false;
          cancelar(anterior);
        }
        pendenteUrl = url;
        await restaurarPosicao();
        if (pendenteUrl === url) pendenteUrl = '';
        if (minhaOrdem !== ordemNavegacao) return;
      }
      const delta = voltar && Number.isInteger(destinoIdx) ? posHist - destinoIdx : 0;
      let c;
      const repetir = async permitir => {
        if (voltar && Number.isInteger(destinoIdx) && c?.restaurado) {
          await restaurarPosicao();
          const passo = destinoIdx - posHist;
          if (passo) {
            descartarVoltar = permitir;
            history.go(passo);
            return;
          }
        }
        navegar(url, origem, modo, permitir, destinoIdx);
      };
      const u = new URL(url);
      const controle = new AbortController();
      c = { chave: principal, alvo: regiao(), nome: rotulo(u), url, aviso, origem, voltar, destinoIdx, delta,
        fundo, abortar: () => controle.abort(), repetir, descartar };
      iniciar(c);
      c.limite = setTimeout(() => falhar(c, 408), prazo);
      try {
        const r = await fetch(url, { signal: controle.signal, mode: 'same-origin', cache: 'no-store', headers: { 'X-Orq-Pagina': '1' } });
        if (!vigente(c)) return;
        if (!r.ok) return falhar(c, r.status);
        const fim = new URL(r.url);
        if (fim.origin !== location.origin || !rota.test(fim.pathname) || !r.headers.get('Content-Type')?.startsWith('text/html')) return falhar(c, 502);
        const html = await r.text();
        if (!vigente(c)) return;
        const doc = new DOMParser().parseFromString(html, 'text/html');
        // A lista de ondas pode usar o topo compacto, sem abas. O recorte
        // autenticado também acompanha o GET no cabeçalho da resposta.
        const lista = fim.pathname === '/ondas' && doc.querySelector('#principal form[action="/ondas"]');
        if (!doc.querySelector('#principal h1') || (!lista && !doc.querySelector('.abas-in')) ||
            !doc.querySelector('.cab #avisos-btn') || !doc.querySelector('.rodape')) return falhar(c, 502);
        c.recorte = doc.getElementById('principal').dataset.recorte || r.headers.get('X-Orq-Recorte');
        if (!c.recorte || (principal.dataset.recorte && c.recorte !== principal.dataset.recorte) ||
            doc.querySelector('.cab-user')?.textContent !== document.querySelector('.cab-user')?.textContent ||
            ativos(doc) !== ativos(document)) return falhar(c, 409);
        c.normalizado = r.redirected;
        fim.hash = u.hash;
        c.url = fim.href;
        if (!proteger(c, doc)) return;
        aplicar(c, doc);
        concluir(c, true);
      } catch {
        if (vigente(c)) falhar(c, 0);
      }
    }
    document.addEventListener('click', e => {
      const a = e.target.closest('a[href]');
      if (!a || a.hasAttribute('data-nativa') || e.defaultPrevented || e.button || e.ctrlKey || e.metaKey || e.altKey || e.shiftKey ||
          a.target || a.hasAttribute('download') || a.origin !== location.origin || !rota.test(a.pathname) ||
          a.closest('.consulta,.detalhe,.cab-conta') || a.getAttribute('href').startsWith('#') || (a.hash && mesmaVista(a.href, atual))) return;
      e.preventDefault();
      navegar(a.getAttribute('href') ? a.href : atual, a);
    });
    document.addEventListener('htmx:afterRequest', e => {
      if (e.detail?.elt?.matches?.('form.resposta') && e.detail.successful && location.href !== atual) {
        atual = location.href;
        history.replaceState({ ...(history.state || {}), htmx: true, orqIdx: posHist }, '', atual);
      }
    });
    document.addEventListener('submit', e => {
      const f = e.target;
      if (e.defaultPrevented || !f.matches('form[action="/ondas"]') || f.method !== 'get' || f.target) return;
      const u = new URL(f.action);
      if (u.origin !== location.origin) return;
      u.search = new URLSearchParams(new FormData(f, e.submitter));
      e.preventDefault();
      navegar(u.href, e.submitter);
    });
    document.addEventListener('htmx:historyCacheMiss', e => {
      e.preventDefault();
      const idx = ultimoPopIdx;
      ultimoPopIdx = null;
      navegadorIdx = Number.isInteger(idx) ? idx : null;
      if (restauracao) {
        const alvo = restauracao.alvoIdx;
        gravarHist(Number.isInteger(idx) ? idx : posHist);
        concluirRestauracao(idx);
        if (Number.isInteger(idx) && idx !== alvo) {
          navegar(location.href, null, 'voltar', undefined, idx);
        }
        return;
      }
      if (Number.isInteger(idx)) gravarHist(idx);
      const d = descartarVoltar;
      descartarVoltar = undefined;
      navegar(location.href, null, 'voltar', d, idx);
    });
    window.addEventListener('hashchange', sincronizarFragmentoNativo);
    window.addEventListener('pagehide', () => {
      geracao++;
      clearTimeout(diario);
      for (const c of ativas.values()) cancelar(c);
    });
    window.addEventListener('pageshow', agendarDiario);

    // Associar os guardas ao disparador, não só ao document. Um XHR
    // atrasado também emite beforeOnLoad quando já perdeu seu ancestral.
    function guardar(elt, target, xhr, aceitar) {
      function conferir(e) {
        if (e.detail.xhr === xhr && !aceitar(e.type)) e.preventDefault();
      }
      elt.addEventListener('htmx:beforeOnLoad', conferir);
      target.addEventListener('htmx:beforeSwap', conferir);
      xhr.addEventListener('loadend', () => {
        elt.removeEventListener('htmx:beforeOnLoad', conferir);
        target.removeEventListener('htmx:beforeSwap', conferir);
      });
    }
    const saidas = new WeakMap();
    document.addEventListener('htmx:beforeSend', e => {
      const { elt, xhr, target } = e.detail;
      if (elt.id === 'vivo') {
        const inicio = geracao;
        guardar(elt, target, xhr, () => inicio === geracao && elt.isConnected &&
          (xhr.status === 401 || xhr.getResponseHeader('X-Orq-Recorte') === principal.dataset.recorte));
        return;
      }
      const c = saidas.get(elt);
      if (!c) return;
      saidas.delete(elt);
      c.abortar = () => xhr.abort();
      xhr.timeout = xhr.timeout || prazo;
      guardar(elt, target, xhr, tipo => {
        if (!vigente(c) || !target.isConnected) return false;
        if (tipo === 'htmx:beforeSwap') return true;
        if (xhr.status !== 200 || !xhr.responseText.trim() ||
            !xhr.getResponseHeader('Content-Type')?.startsWith('text/html') ||
            (c.chave === principal && !xhr.responseText.includes('id="pend-conteudo"'))) {
          falhar(c, xhr.status);
          return false;
        }
        if (xhr.getResponseHeader('X-Orq-Recorte') !== principal.dataset.recorte) {
          falhar(c, 409);
          return false;
        }
        if (c.chave === principal) {
          if (!proteger(c)) return false;
          invalidarFilhos();
        }
        return true;
      });
      xhr.addEventListener('timeout', () => falhar(c, 408));
      xhr.addEventListener('error', () => falhar(c, 0));
      xhr.addEventListener('abort', () => { if (vigente(c)) cancelar(c, true); });
      xhr.addEventListener('loadend', () => {
        if (!vigente(c)) return;
        if (c.chave === principal) registrarFiltro();
        concluir(c, true);
      });
    });
    function registrarFiltro() {
      posicoes.set(atual, [scrollX, scrollY]);
      atual = location.href;
      posHist++;
      navegadorIdx = posHist;
      history.replaceState({ ...(history.state || {}), htmx: true, orqIdx: posHist }, '', atual);
    }
    function fragmento(d, filtro, valores, descartar) {
      const origem = d.elt;
      if (!origem.isConnected) return;
      const repetir = permitir => fragmento(d, filtro, valores, permitir);
      if (filtro && fila.pendentes()) return fila.espera('vista', () => repetir(descartar));
      const chave = filtro ? principal : origem.closest('.pend');
      if (!chave || (!filtro && chave.querySelector('form[aria-busy=true]'))) return;
      const pedido = d.path + JSON.stringify(valores);
      if (ativas.get(chave)?.pedido === pedido) return;
      let no = aviso;
      let nome;
      const form = filtro ? (origem.matches('form') ? origem : origem.form) : null;
      if (filtro) {
        for (const [k, v] of valores) {
          const campo = form && form.elements.namedItem(k);
          if (campo) campo.value = v;
        }
        if (origem.matches('select')) {
          nome = 'Filtrando pendências por ' + origem.closest('label').querySelector('.filtro-rot').textContent +
            ' · ' + origem.selectedOptions[0].textContent;
        } else if (origem.matches('input')) {
          const rot = origem.closest('label')?.querySelector('.filtro-rot')?.textContent || 'Onda';
          nome = 'Filtrando pendências por ' + rot + (origem.value ? ' · ' + origem.value : '');
        } else {
          nome = 'Filtrando pendências';
        }
      } else {
        no = chave.querySelector(':scope > .consulta');
        if (!no) {
          no = document.createElement('div');
          no.className = 'consulta';
          no.append(aviso.firstElementChild.cloneNode(false));
          d.target.before(no);
        }
        nome = 'Carregando ' + chave.querySelector('.pend-chave').textContent;
      }
      const c = { chave, pedido, origem, nome, aviso: no, alvo: d.target, repetir, descartar,
        restaurar: filtro && form ? () => form.reset() : null };
      iniciar(c);
      reabrir.delete(chave);
      saidas.set(origem, c);
      d.issueRequest(true);
      if (saidas.delete(origem)) concluir(c);
    }
    document.addEventListener('htmx:confirm', e => {
      const d = e.detail;
      if (d.verb !== 'get') return;
      const filtro = d.elt.matches('.filtros select, .filtros input[name="onda"], form.filtros');
      if (!filtro && !d.target.matches('.pend-corpo')) return;
      e.preventDefault();
      const form = d.elt.matches('form') ? d.elt : d.elt.form;
      fragmento(d, filtro, filtro && form ? [...new FormData(form)] : []);
    });
    document.addEventListener('htmx:afterRequest', e => {
      if ((e.detail?.elt?.matches?.('form.resposta') || e.detail?.elt?.id === 'pend-fila-host') && e.detail.successful && location.href !== atual) {
        atual = location.href;
        history.replaceState({ ...(history.state || {}), htmx: true, orqIdx: posHist }, '', atual);
      }
    });
    function invalidarAoEnviar(form) {
      geracao++;
      const corpo = form && form.closest ? ativas.get(form.closest('.pend')) : null;
      if (corpo) cancelar(corpo);
      const c = ativas.get(principal);
      if (c) {
        cancelar(c);
        fila.espera('vista', () => c.repetir());
      }
    }
    if (fila && typeof fila.aoEnviar === 'function') fila.aoEnviar(invalidarAoEnviar);
    document.addEventListener('submit', e => {
      if (!e.target.matches(campos)) return;
      invalidarAoEnviar(e.target);
    }, true);
  }
  function filtroOndaDigitos() {
    const PERMITIDAS = new Set(['Backspace', 'Delete', 'Tab', 'Enter', 'Escape', 'ArrowLeft', 'ArrowRight', 'ArrowUp', 'ArrowDown', 'Home', 'End']);
    const valorNoFoco = new WeakMap();
    const alteradoPorJS = new WeakSet();
    document.addEventListener('focusin', function (e) {
      const el = e.target;
      if (!el || !el.matches || !el.matches('input.filtro-onda')) return;
      valorNoFoco.set(el, el.value);
    });
    document.addEventListener('keydown', function (e) {
      const el = e.target;
      if (!el || !el.matches || !el.matches('input.filtro-onda')) return;
      if (e.ctrlKey || e.metaKey || e.altKey || PERMITIDAS.has(e.key)) return;
      if (e.key.length === 1 && !/^[0-9]$/.test(e.key)) e.preventDefault();
    });
    document.addEventListener('beforeinput', function (e) {
      const el = e.target;
      if (!el || !el.matches || !el.matches('input.filtro-onda')) return;
      if (typeof e.data === 'string' && /\D/.test(e.data)) e.preventDefault();
    });
    document.addEventListener('paste', function (e) {
      const el = e.target;
      if (!el || !el.matches || !el.matches('input.filtro-onda')) return;
      e.preventDefault();
      if (!valorNoFoco.has(el)) valorNoFoco.set(el, el.value);
      const bruto = (e.clipboardData || window.clipboardData)?.getData('text') || '';
      const limpo = bruto.replace(/\D+/g, '');
      if (limpo !== el.value) {
        el.value = limpo;
        alteradoPorJS.add(el);
      }
    });
    document.addEventListener('input', function (e) {
      const el = e.target;
      if (!el || !el.matches || !el.matches('input.filtro-onda')) return;
      if (/\D/.test(el.value)) {
        el.value = el.value.replace(/\D+/g, '');
        alteradoPorJS.add(el);
      }
    });
    document.addEventListener('change', function (e) {
      const el = e.target;
      if (!el || !el.matches || !el.matches('input.filtro-onda')) return;
      alteradoPorJS.delete(el);
      valorNoFoco.set(el, el.value);
    });
    document.addEventListener('submit', function (e) {
      const el = e.target && e.target.querySelector && e.target.querySelector('input.filtro-onda');
      if (el) {
        alteradoPorJS.delete(el);
        valorNoFoco.set(el, el.value);
      }
    }, true);
    document.addEventListener('focusout', function (e) {
      const el = e.target;
      if (!el || !el.matches || !el.matches('input.filtro-onda')) return;
      if (!alteradoPorJS.has(el)) return;
      alteradoPorJS.delete(el);
      const inicial = valorNoFoco.get(el) ?? '';
      if (el.value !== inicial) {
        valorNoFoco.set(el, el.value);
        el.dispatchEvent(new Event('change', { bubbles: true }));
      }
    });
  }
  consultas(envios());
  retencao();
  pendenciasA1();
  copiar();
  filtroOndaDigitos();
  window.addEventListener('hashchange', abrirAlvo);
  document.addEventListener('htmx:afterSettle', function (e) { abasDaSpec(e.target && e.target.querySelectorAll ? e.target : document); });
  document.addEventListener('DOMContentLoaded', function () {
    abas();
    abasDaSpec();
    abrirAlvo();
  });
})();
