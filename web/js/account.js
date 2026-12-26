// The box with the name, the mailboxes, settings and logout on top of a page.

$(window).on('click', function(e) {
    if ($(e.target).closest('.dropbtn').length == 0) {
        $('.dropdown-content').hide();
    }
});

function toggleDropDown(dd) {
    $('#'+dd).toggle();
}

// The mailbox that was open before a page without one, like the settings.
function lastMailbox() {
    return sessionStorage.getItem('mailbox') || '0';
}

// loadStatusLine gives the account, or null after it has shown an error.
function loadStatusLine(mailbox) {
    if (mailbox === null) {
        return Promise.resolve(null);
    }

    return api.mail.getAccount({}).then(function(account) {
        $('#statusLine').empty().append(drawAccount(account, account.mailboxes[mailbox] === undefined ? 0 : mailbox));
        return account;
    }, function(error) {
        showToast(Severity.Critical, 'Unable to load status line: ' + api.failure(error).text);
        return null;
    });
}

function logout() {
    window.location.href = '/logout';
}

function settings() {
    window.location.href = '/settings';
}
