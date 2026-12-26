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

function loadStatusLine(mailbox) {
    if (mailbox === null) {
        return
    }

    $.ajax({
        url: '/m/' + mailbox + '/statusLine',
        type: 'POST',
        success: function(result) {
            $('#statusLine').html(result);
        },
        error: function(jqXHR, textStatus, errorThrown) {
            showToast(Severity.Critical, 'Unable to load status line: ' + errorThrown + ' ' + textStatus);
        }
    });
}

function logout() {
    window.location.href = '/logout';
}

function settings() {
    window.location.href = '/settings';
}
