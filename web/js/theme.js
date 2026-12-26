// The themes of css/gostfix.css. It runs before the page is shown, so that it never
// flashes in another theme. The choice is stored in the browser.
const themes = findThemes();

// Every block [data-theme=...] with a --name is a theme.
function findThemes() {
    var found = {};
    for (const sheet of document.styleSheets) {
        let rules = [];
        try {
            rules = sheet.cssRules;
        } catch (e) {} // of an extension from elsewhere
        for (const rule of rules) {
            const theme = /^\[data-theme="?([\w-]+)"?\]$/.exec(rule.selectorText);
            const name = theme && rule.style.getPropertyValue('--name').trim().replace(/^['"]|['"]$/g, '');
            if (name) {
                found[theme[1]] = name;
            }
        }
    }
    return found;
}

// Without a choice it depends on the system.
function currentTheme() {
    var theme = null;
    try {
        theme = localStorage.getItem('theme');
    } catch (e) {} // storage may be forbidden
    if (Object.hasOwn(themes, theme)) {
        return theme;
    }
    return window.matchMedia('(prefers-color-scheme: dark)').matches ? 'dark' : 'light';
}

function setTheme(theme) {
    document.documentElement.dataset.theme = theme;
    try {
        localStorage.setItem('theme', theme);
    } catch (e) {} // then it is only for this page
}

// The choice in the settings, each theme with a preview in its own colors.
function initThemes() {
    Object.keys(themes).forEach(function(theme) {
        var input = $('<input type="radio" name="theme">').prop('checked', theme == currentTheme());
        input.on('change', function() { setTheme(theme); });
        var preview = $('<span class="preview"><i></i><i></i><i></i></span>').attr('data-theme', theme);
        var name = $('<span class="row"></span>').append(input).append($('<span></span>').text(themes[theme]));
        $('#themes').append($('<label class="theme"></label>').append(preview).append(name));
    });
}

document.documentElement.dataset.theme = currentTheme();
