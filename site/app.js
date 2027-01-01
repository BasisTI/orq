/* Progressive enhancement para o site estático do orq.
 * A página funciona integralmente sem JavaScript.
 */
(function () {
  'use strict';

  var root = document.documentElement;
  var themeBtn = document.getElementById('theme-toggle');
  var STORAGE_KEY = 'orq-site-theme';

  function preferredTheme() {
    try {
      var saved = window.localStorage.getItem(STORAGE_KEY);
      if (saved === 'light' || saved === 'dark') {
        return saved;
      }
    } catch (_) {
      /* storage indisponível */
    }
    return window.matchMedia && window.matchMedia('(prefers-color-scheme: dark)').matches
      ? 'dark'
      : 'light';
  }

  function applyTheme(theme, persist) {
    root.setAttribute('data-theme', theme);
    if (themeBtn) {
      var isDark = theme === 'dark';
      themeBtn.setAttribute('aria-pressed', isDark ? 'true' : 'false');
      themeBtn.textContent = isDark ? 'Tema claro' : 'Tema escuro';
    }
    if (persist) {
      try {
        window.localStorage.setItem(STORAGE_KEY, theme);
      } catch (_) {
        /* ignora */
      }
    }
  }

  applyTheme(preferredTheme(), false);

  if (themeBtn) {
    themeBtn.addEventListener('click', function () {
      var next = root.getAttribute('data-theme') === 'dark' ? 'light' : 'dark';
      applyTheme(next, true);
    });
  }

  /* Menu mobile */
  var navToggle = document.getElementById('nav-toggle');
  var navMobile = document.getElementById('nav-mobile');

  if (navToggle && navMobile) {
    navToggle.addEventListener('click', function () {
      var open = navMobile.classList.toggle('is-open');
      navToggle.setAttribute('aria-expanded', open ? 'true' : 'false');
    });

    navMobile.addEventListener('click', function (ev) {
      if (ev.target && ev.target.tagName === 'A') {
        navMobile.classList.remove('is-open');
        navToggle.setAttribute('aria-expanded', 'false');
      }
    });

    document.addEventListener('keydown', function (ev) {
      if (ev.key === 'Escape' && navMobile.classList.contains('is-open')) {
        navMobile.classList.remove('is-open');
        navToggle.setAttribute('aria-expanded', 'false');
        navToggle.focus();
      }
    });
  }

  /* Abas de instalação */
  var tabButtons = Array.prototype.slice.call(document.querySelectorAll('[role="tab"]'));
  if (tabButtons.length > 0) {
    function activateTab(btn) {
      var targetId = btn.getAttribute('aria-controls');
      tabButtons.forEach(function (other) {
        var active = other === btn;
        other.setAttribute('aria-selected', active ? 'true' : 'false');
        other.setAttribute('tabindex', active ? '0' : '-1');
        var panelId = other.getAttribute('aria-controls');
        var panel = panelId ? document.getElementById(panelId) : null;
        if (panel) {
          panel.hidden = !active;
        }
      });
      if (targetId) {
        var activePanel = document.getElementById(targetId);
        if (activePanel) {
          activePanel.hidden = false;
        }
      }
    }

    tabButtons.forEach(function (btn, idx) {
      btn.addEventListener('click', function () {
        activateTab(btn);
      });
      btn.addEventListener('keydown', function (ev) {
        var nextIdx = null;
        if (ev.key === 'ArrowRight') nextIdx = (idx + 1) % tabButtons.length;
        if (ev.key === 'ArrowLeft') nextIdx = (idx - 1 + tabButtons.length) % tabButtons.length;
        if (nextIdx !== null) {
          ev.preventDefault();
          activateTab(tabButtons[nextIdx]);
          tabButtons[nextIdx].focus();
        }
      });
    });

    /* Inicializa escondendo apenas os painéis inativos quando JS está ativo */
    var initial = tabButtons.find(function (b) {
      return b.getAttribute('aria-selected') === 'true';
    }) || tabButtons[0];
    activateTab(initial);
  }

  /* Botões de copiar comando */
  var copyButtons = Array.prototype.slice.call(document.querySelectorAll('[data-copy-target]'));
  copyButtons.forEach(function (btn) {
    var originalLabel = btn.getAttribute('data-label') || btn.textContent || 'Copiar';
    btn.setAttribute('data-label', originalLabel);
    var resetTimer = null;

    btn.addEventListener('click', function () {
      var id = btn.getAttribute('data-copy-target');
      var codeEl = id ? document.getElementById(id) : null;
      if (!codeEl || !navigator.clipboard) return;
      var text = codeEl.textContent || '';
      navigator.clipboard.writeText(text.trim()).then(function () {
        if (resetTimer !== null) {
          window.clearTimeout(resetTimer);
        }
        btn.textContent = 'Copiado';
        resetTimer = window.setTimeout(function () {
          btn.textContent = originalLabel;
          resetTimer = null;
        }, 1600);
      }).catch(function () {
        /* sem permissão de clipboard */
      });
    });
  });
})();
