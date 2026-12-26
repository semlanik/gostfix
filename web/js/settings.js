// The submenus of the settings. Each one is a .settingsPage with a button
// in the menu, and is opened by the hash of the address, like /settings#security.
function initSettings() {
    $(window).on('hashchange', showSettingsPage);
    $('#settingsMenu').on('click', '[data-page]', function() {
        // Without a history entry, so that "Back" leaves the settings.
        window.location.replace('#' + $(this).attr('data-page'));
    });
    showSettingsPage();

    addValidation('#fullNameField', '#userForm', validateFullName);
    validateForm('#userForm');
    addValidation('#passwordField', '#passwordForm', validatePassword);
    validateForm('#passwordForm');

    $('#userForm').on('submit', function(event) {
        event.preventDefault();
        updateUser(this, 'Your name was changed', 'Unable to change your name');
    });
    $('#passwordForm').on('submit', function(event) {
        event.preventDefault();
        updateUser(this, 'Your password was changed', 'Unable to change your password');
    });
}

function showSettingsPage() {
    var pages = $('.settingsPage');
    var page = pages.filter(function() { return '#' + this.id == window.location.hash; });
    if (page.length == 0) {
        page = pages.first();
    }
    pages.prop('hidden', true);
    page.prop('hidden', false);
    $('#settingsMenu [data-page]').each(function() {
        var current = $(this).attr('data-page') == page.attr('id');
        $(this).toggleClass('current', current).attr('aria-current', current ? 'page' : null);
    });
}

// updateUser sends one of the forms, the server keeps what isn't in it.
function updateUser(form, done, failed) {
    const value = function(name) { return $(form).find('[name=' + name + ']').val() || ''; };
    api.settings.updateAccount({
        oldPassword: value('oldPassword'), password: value('password'), fullName: value('fullName')
    }).then(function() {
        showToast(Severity.Normal, done);
        $(form).find('input[type=password], .password input').val('').trigger('input');
        loadStatusLine(lastMailbox());
    }, function(error) {
        const failure = api.failure(error);
        showToast(Severity.Warning, failed + ': ' + (failure.reason == 'WRONG_PASSWORD' ? 'the current password is wrong' : failure.text));
    });
}
