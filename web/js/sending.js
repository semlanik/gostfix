// "Sending" in the settings: one row for each mailbox, whether it can send mail.
var sendingBusy = false; // a change is on its way, all buttons are disabled

function initSending() {
    loadSending();
}

function loadSending() {
    return api.mail.getAccount({}).then(function(account) {
        $('#sendingNote').text('');
        showSending(account);
    }, function() {
        $('#sendingMailboxes').empty();
        $('#sendingNote').text('Unable to read which addresses can send. Reload the page to try again.');
    });
}

function showSending(account) {
    const rows = $('#sendingMailboxes').empty();
    account.mailboxes.forEach(function(mailbox) {
        const on = !account.receiveOnly.includes(mailbox);
        const button = $('<button type="button" class="btn second"></button>').text(on ? 'Turn off' : 'Turn on');
        button.on('click', function() { setSending(mailbox, !on); });
        const row = $('<div class="encryptionRow"></div>');
        row.append($('<div class="encryptionMailbox cut"></div>').text(mailbox).prop('title', mailbox));
        row.append($('<div class="encryptionStatus"></div>').text(on ? 'Can send' : 'Only receives'));
        row.append(button);
        rows.append(row);
    });
}

function setSending(mailbox, on) {
    if (sendingBusy) {
        return;
    }
    sendingBusy = true;
    $('#sendingMailboxes button').prop('disabled', true);
    api.settings.setSending({mailbox: mailbox, on: on}).then(function() {
        showToast(Severity.Normal, on ? mailbox + ' can send mail' : mailbox + ' only receives mail now');
    }, function(error) {
        showToast(Severity.Critical, 'Unable to change ' + mailbox + ': ' + api.failure(error).text);
    }).then(loadSending).then(function() {
        sendingBusy = false;
    });
}
