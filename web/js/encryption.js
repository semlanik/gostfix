// "Encryption" in the settings under Security: one row for each mailbox, and popups
// that explain the consequences before anything is changed.
var encryptionState = null; // the last answer of the server
var encryptionTimer = null;
var encryptionAction = null; // what the open popup asks for
var recoveryDone = ''; // the toast after the popup with the recovery key, which would hide it

const encryptionInterval = 2000;

function loadEncryption(options) {
    clearTimeout(encryptionTimer);
    api.settings.getEncryption({}, options).then(function(answer) {
        encryptionState = answer;
        showEncryption();
        if (answer.mailboxes.some(isConverting)) {
            encryptionTimer = setTimeout(function() { loadEncryption(api.background); }, encryptionInterval);
        }
    }, function() {
        $('#encryptionNote').text('Unable to read the state of the encryption. Reload the page to try again.');
    });
}

// Nothing happens anymore after a failure or while the keys are missing.
function isConverting(mailbox) {
    return (mailbox.state == 'sealing' || mailbox.state == 'opening') && !mailbox.failed && !mailbox.waiting;
}

function isEncrypting(mailbox) {
    return mailbox.state == 'sealing' || mailbox.state == 'on';
}

function encryptionText(mailbox) {
    var progress = mailbox.remaining + ' of ' + mailbox.total + ' mails left';
    if (mailbox.failed) {
        return (mailbox.state == 'sealing' ? 'Not everything is encrypted, ' : 'Not everything is decrypted, ') + progress;
    }
    if (mailbox.waiting) {
        return 'Off, but ' + mailbox.remaining + ' mails stay encrypted until the recovery key is entered';
    }
    switch (mailbox.state) {
    case 'on':
        return 'On';
    case 'sealing':
        return 'Encrypting, ' + progress;
    case 'opening':
        return 'Decrypting, ' + progress;
    }
    return 'Off';
}

function encryptionButton(text, action, mailbox) {
    return $('<button type="button" class="btn second"></button>').text(text).on('click', function() {
        openEncryptionDialog(action, mailbox);
    });
}

function showEncryption() {
    var note = '';
    if (encryptionState.locked) {
        note = 'Your encrypted mails are locked, because your password was set without the old one. Enter your recovery key to read them.';
    } else if (!encryptionState.allowed) {
        note = 'The administrator of this server doesn\'t allow to encrypt more mailboxes.';
    }
    $('#encryptionNote').text(note);

    var rows = $('#encryptionMailboxes').empty();
    var hasKeys = false;
    encryptionState.mailboxes.forEach(function(mailbox) {
        var row = $('<div class="encryptionRow"></div>');
        row.append($('<div class="encryptionMailbox cut"></div>').text(mailbox.mailbox).prop('title', mailbox.mailbox));
        row.append($('<div class="encryptionStatus"></div>').text(encryptionText(mailbox)));
        hasKeys = hasKeys || mailbox.state != 'off';
        if (mailbox.failed) {
            row.append(encryptionButton('Try again', isEncrypting(mailbox) ? 'retryOn' : 'retryOff', mailbox));
        }
        if (isEncrypting(mailbox)) {
            row.append(encryptionButton('Turn off', 'off', mailbox));
        } else if (encryptionState.allowed && !encryptionState.locked) {
            row.append(encryptionButton('Turn on', 'on', mailbox));
        }
        rows.append(row);
    });

    $('#encryptionUnlock').toggle(encryptionState.locked);
    $('#encryptionRecovery').toggle(hasKeys && !encryptionState.locked);
}

// The text of the popup: title, name of the button, and one paragraph per line.
function encryptionQuestion(action, mailbox) {
    var mails = mailbox ? mailbox.total + (mailbox.total == 1 ? ' mail' : ' mails') : '';
    switch (action) {
    case 'on':
        return {
            title: 'Encrypt ' + mailbox.mailbox + '?',
            button: 'Turn on',
            text: [
                'The texts and attachments of ' + mails + ' and of all new ones will be encrypted. They can only be read with your password.',
                'If you lose both your password and your recovery key, they are lost forever. Nobody can help you then, not even the administrator.',
                'Not encrypted: sender, recipients, subject, date, folder, read state and the names of attachments.',
                'Old backups, copies that other people have, and for some time traces on the disk of the server stay readable.',
                'It takes a while. You can use the mailbox meanwhile.'
            ]
        };
    case 'off': {
        var text = [
            'The texts and attachments of ' + mails + ' and of all new ones will be readable for everybody who gets the database, the files or a new backup of the server.',
            'It takes a while. You can use the mailbox meanwhile.'
        ];
        if (encryptionState.locked) {
            text.push('Your keys are locked: the mails that are encrypted now stay unreadable until you enter your recovery key.');
        }
        return {title: 'Turn off the encryption of ' + mailbox.mailbox + '?', button: 'Turn off', text: text};
    }
    case 'retryOn':
        return {title: 'Try again', button: 'Try again', text: ['The mails of ' + mailbox.mailbox + ' that are left will be encrypted.']};
    case 'retryOff':
        return {title: 'Try again', button: 'Try again', text: ['The mails of ' + mailbox.mailbox + ' that are left will be decrypted.']};
    case 'recovery':
        return {title: 'Make a new recovery key?', button: 'New recovery key', text: ['Your old recovery key won\'t work anymore.']};
    case 'unlock':
        return {title: 'Unlock your encrypted mails', button: 'Unlock', text: ['Enter the recovery key that you got when you turned on the encryption.']};
    }
}

function openEncryptionDialog(action, mailbox) {
    var question = encryptionQuestion(action, mailbox);
    encryptionAction = {action: action, mailbox: mailbox, running: false};
    $('#encryptionTitle').text(question.title);
    var text = $('#encryptionText').empty();
    question.text.forEach(function(line) {
        text.append($('<p></p>').text(line));
    });
    $('#encryptionError').text('');
    $('#encryptionPassword').val('');
    $('#encryptionRecoveryKey').val('');
    $('#encryptionRecoveryKeyField').toggle(action == 'unlock');
    $('#encryptionConfirm').text(question.button).prop('disabled', false);
    $('#encryptionDialog')[0].showModal();
    // Enter must not confirm by accident.
    $('#encryptionCancel').trigger('focus');
    // On a low screen the focus scrolls down, but the warning has to be read first.
    $('#encryptionDialog')[0].scrollTop = 0;
}

function closeEncryptionDialog() {
    clearEncryptionDialog();
    $('#encryptionDialog')[0].close();
}

function clearEncryptionDialog() {
    $('#encryptionPassword').val('');
    $('#encryptionRecoveryKey').val('');
}

function confirmEncryption() {
    var current = encryptionAction;
    if (current.running) {
        return;
    }
    current.running = true;
    $('#encryptionConfirm').prop('disabled', true);
    $('#encryptionError').text('');
    const password = $('#encryptionPassword').val();
    encryptionRequest(current, password, $('#encryptionRecoveryKey').val()).then(function(answer) {
        // Another popup may be open meanwhile.
        if (encryptionAction === current) {
            closeEncryptionDialog();
        }
        const done = current.action == 'on' ? 'Encryption turned on for ' + current.mailbox.mailbox : '';
        if (answer.recoveryKey) {
            showRecoveryKey(answer.recoveryKey, done);
        } else if (done) {
            showToast(Severity.Normal, done);
        }
        loadEncryption();
    }, function(error) {
        current.running = false;
        if (encryptionAction !== current) {
            return;
        }
        $('#encryptionConfirm').prop('disabled', false);
        $('#encryptionError').text(encryptionError(api.failure(error), current.action));
    });
}

function encryptionRequest(current, password, recoveryKey) {
    switch (current.action) {
    case 'recovery':
        return api.settings.createRecoveryKey({password: password});
    case 'unlock':
        return api.settings.unlockKeys({password: password, recoveryKey: recoveryKey});
    }
    const on = current.action == 'on' || current.action == 'retryOn';
    return api.settings.setEncryption({password: password, mailbox: current.mailbox.mailbox, on: on});
}

function encryptionError(failure, action) {
    switch (failure.reason) {
    case 'WRONG_PASSWORD':
        return 'The password is wrong, or you aren\'t signed in anymore.';
    case 'ENCRYPTION_FORBIDDEN':
        return 'The administrator of this server doesn\'t allow it.';
    }
    switch (failure.code) {
    case 'INVALID_ARGUMENT':
        return action == 'unlock' ? 'The recovery key is wrong.' : 'This mailbox can\'t be changed. Reload the page.';
    case 'FAILED_PRECONDITION':
        return 'Your keys are locked or your account was changed meanwhile. Reload the page.';
    case 'UNAVAILABLE':
        return 'The server doesn\'t answer. Reload the page to see the current state.';
    }
    return 'The server couldn\'t do it. Nothing was lost, try again.';
}

function showRecoveryKey(key, done) {
    recoveryDone = done;
    $('#recoveryKey').text(key);
    $('#recoveryDialog')[0].showModal();
}

function initEncryption() {
    $('#encryptionCancel').on('click', closeEncryptionDialog);
    $('#encryptionDialog').on('close', clearEncryptionDialog); // also with Escape
    $('#encryptionForm').on('submit', function(event) {
        event.preventDefault();
        confirmEncryption();
    });
    $('#encryptionUnlock').on('click', function() { openEncryptionDialog('unlock', null); });
    $('#encryptionRecovery').on('click', function() { openEncryptionDialog('recovery', null); });
    // The key is shown only once, so Escape must not close it. Browsers ignore
    // preventDefault if Escape is pressed again, then the popup comes back.
    $('#recoveryDialog').on('cancel', function(event) { event.preventDefault(); });
    $('#recoveryDialog').on('close', function() {
        if ($('#recoveryKey').text() != '') {
            $('#recoveryDialog')[0].showModal();
        }
    });
    $('#recoveryStored').on('click', function() {
        $('#recoveryKey').text('');
        $('#recoveryDialog')[0].close();
        if (recoveryDone) {
            showToast(Severity.Normal, recoveryDone);
            recoveryDone = '';
        }
    });
    loadEncryption();
}
