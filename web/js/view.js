// It draws what the API sends. Other people write the mails: their data goes into
// the page only as text or as values of attributes, never as a part of HTML.

// documentStart is for the frame that shows a mail. Links open in a new tab.
const documentStart = '<!DOCTYPE html><meta charset="utf-8"><base target="_blank">' +
    '<style>body{margin:12px;font-family:sans-serif;overflow-wrap:anywhere}</style>';

const lockedText = 'This mail is encrypted. Sign in again, or enter your recovery key in the settings under Security.';

function icon(name) {
    return $('<span class="icon"></span>').addClass('icon-' + name);
}

function iconButton(title, picture, onclick) {
    return $('<button type="button" class="iconBtn"></button>')
        .attr('title', title).attr('aria-label', title).append(picture).on('click', onclick);
}

function stopClick(event) {
    event.stopPropagation();
}

function drawAccount(account, index) {
    const others = account.mailboxes.map(function(address, number) {
        return {address: address, number: number};
    }).filter(function(mailbox) { return mailbox.number != index; });
    const address = account.mailboxes[index] || '';
    const names = $('<span class="cut"></span>').append(
        $('<b></b>').text(account.fullName), $('<br>'), $('<span class="soft"></span>').text(address));

    var mailbox = $('<span class="mailbox"></span>').append(names);
    if (others.length > 0) {
        mailbox = $('<button type="button" class="mailbox dropbtn" title="Other mailboxes"></button>')
            .append(names, icon('down')).on('click', function() { toggleDropDown('emailSelector'); });
    }
    const card = $('<div class="account card row"></div>').append(
        $('<span class="avatar"></span>').text((Array.from(account.fullName || address)[0] || '').toUpperCase()),
        mailbox,
        iconButton('Settings', icon('settings'), function() { settings(); }),
        iconButton('Sign out', icon('logout'), function() { logout(); }));
    if (others.length == 0) {
        return card;
    }
    return card.add($('<div id="emailSelector" class="dropdown-content card"></div>').append(others.map(function(mailbox) {
        return $('<a class="cut"></a>').attr('href', '/m/' + mailbox.number).text(mailbox.address);
    })));
}

function drawFolders(folders) {
    return $(folders.map(function(stat) {
        return $('<button type="button" class="folder"></button>').attr('id', 'folder' + stat.folder)
            .toggleClass('unread', stat.unread > 0)
            .append($('<span class="cut"></span>').text(stat.folder),
                $('<span></span>').attr('id', 'folderStats' + stat.folder).text(stat.unread > 0 ? stat.unread : ''))
            .on('click', function() { openFolder(stat.folder); })[0];
    }));
}

// search is null or {text, all}. headersOnly: some of the searched mails are encrypted.
function drawMailList(mails, search, headersOnly) {
    const elements = [];
    if (headersOnly) {
        elements.push($('<div class="note"></div>').text('Encrypted mails are only searched by sender, recipients and subject')[0]);
    }
    if (mails.length == 0) {
        elements.push($('<div class="empty"></div>').text(search ? 'No mails found' : 'Folder is empty')[0]);
    } else {
        const showFolder = search && search.all;
        mails.forEach(function(mail) { elements.push(mailRow(mail, showFolder)[0]); });
    }
    return $(elements);
}

function drawFiles(attachments) {
    return attachments.map(function(file) {
        return $('<button type="button" class="chip"></button>')
            .append(icon('attachment'), $('<span class="cut"></span>').text(file.fileName))
            .on('click', function() { downloadAttachment(file.id, file.fileName); });
    });
}

function readButton(mail, id) {
    const picture = icon(mail.read ? 'read' : 'unread').attr('id', id + mail.id);
    return iconButton('Mark as read or unread', picture, function() { toggleRead(mail.id); });
}

// spamButton returns null for mails that can't be marked: sent ones, and those in the trash.
function spamButton(mail, callback) {
    if (mail.trash || mail.folder == 'Sent' && !mail.spam) {
        return null;
    }
    return iconButton(mail.spam ? 'Not spam' : 'Spam', icon(mail.spam ? 'not-spam' : 'spam'), function() { markSpam(mail.id, !mail.spam, callback); });
}

// rowLabels returns what the open folder doesn't tell about a mail. In the trash these
// are spam and sent ones, in a search in all mails it is the folder of each mail.
function rowLabels(mail, showFolder) {
    if (mail.trash) {
        return [mail.spam ? 'Spam' : '', mail.folder == 'Sent' ? 'Sent' : ''].filter(Boolean);
    }
    return showFolder ? [mail.spam ? 'Spam' : mail.folder] : [];
}

function mailRow(mail, showFolder) {
    const row = $('<div class="mail"></div>').attr('id', 'mail' + mail.id).addClass(mail.read ? 'read' : 'unread')
        .toggleClass('sentMail', mail.folder == 'Sent').toggleClass('spamMail', mail.spam)
        .on('click', function() { mailOpen(mail.id); });
    const sender = $('<span class="cut"></span>').attr('title', mail.from);
    rowLabels(mail, showFolder).forEach(function(label) { sender.append($('<span class="mailFolder"></span>').text(label)); });
    sender.append($('<span></span>').text(mail.sender));
    // Clicks on what is inside must not open the mail.
    row.append(
        $('<label class="check"></label>').on('click', stopClick).append(
            $('<input type="checkbox" aria-label="Select">').attr('id', 'mailCheckbox' + mail.id)
                .on('click', function() { toggleMailSelection(mail.id); })),
        sender,
        $('<button type="button" class="subject cut"></button>').text(mail.subject || '(no subject)'),
        $('<span class="end"></span>').append(
            $('<span class="actions"></span>').on('click', stopClick).append(
                readButton(mail, 'readListIcon'),
                iconButton('Restore', icon('restore'), function() { restoreMail(mail.id, closeMail); }).addClass('restore'),
                spamButton(mail),
                iconButton('Remove', icon('remove'), function() { removeMail(mail.id, function() {}); })),
            $('<span class="date soft"></span>').attr('id', 'mailDate' + mail.id).text(dateText(mail.date))));
    if (mail.attachments.length > 0) {
        row.append($('<div class="files row wrap"></div>').on('click', stopClick).append(drawFiles(mail.attachments)));
    }
    return row;
}

function drawDetails(answer) {
    const mail = answer.mail;
    const head = $('<div class="row"></div>').append(
        $('<h1 class="fill cut"></h1>').attr('title', mail.subject).text(mail.subject || '(no subject)'));
    if (!answer.locked) {
        head.append(sendingButton(iconButton('Reply', icon('reply'), function() { replyToMail(answer, false); })));
        if (answer.replyAllCc.length > 0) {
            head.append(sendingButton(iconButton('Reply all', icon('reply-all'), function() { replyToMail(answer, true); })));
        }
    }
    head.append(readButton(mail, 'readIcon'));
    if (mail.trash) {
        head.append(iconButton('Restore', icon('restore'), function() { restoreMail(mail.id, closeMail); }));
    }
    head.append(
        spamButton(mail, closeMail),
        iconButton('Remove', icon('remove'), function() { removeMail(mail.id, closeMail); }),
        iconButton('Close', icon('close'), function() { closeDetails(); }));

    const view = $('<div class="view"></div>').append(head, $('<div></div>').append(
        $('<div class="cut"></div>').attr('title', mail.from).append($('<b></b>').text(mail.from)),
        $('<div class="cut soft"></div>').attr('title', mail.to).text('To: ' + mail.to),
        mail.cc ? $('<div class="cut soft"></div>').attr('title', mail.cc).text('Cc: ' + mail.cc) : null));
    if (mail.attachments.length > 0) {
        view.append($('<div class="row wrap"></div>').append(drawFiles(mail.attachments)));
    }
    // The mail comes last: only the sandbox makes its scripts harmless.
    return view.append($('<iframe></iframe>').attr('title', 'Mail')
        .attr('sandbox', 'allow-popups allow-popups-to-escape-sandbox')
        .attr('referrerpolicy', 'no-referrer')
        .attr('srcdoc', mailDocument(answer)));
}

function escapeText(text) {
    const names = {'&': '&amp;', '<': '&lt;', '>': '&gt;', '"': '&quot;', "'": '&#39;'};
    return text.replace(/[&<>"']/g, function(character) { return names[character]; });
}

// mailDocument returns the page in the frame.
function mailDocument(answer) {
    if (answer.richText && !answer.locked) {
        return documentStart + answer.richText;
    }
    return documentStart + '<div style="white-space:pre-wrap">' + escapeText(answer.locked ? lockedText : answer.plainText) + '</div>';
}

function dateText(seconds) {
    const today = new Date();
    const date = new Date(Number(seconds) * 1000);
    if (today.toDateString() == date.toDateString()) {
        return date.toLocaleTimeString('en-US', {hour: '2-digit', minute: '2-digit', hourCycle: 'h23'});
    }
    if (today.getFullYear() == date.getFullYear()) {
        return date.toLocaleDateString('en-US', {day: 'numeric', month: 'short'});
    }
    return date.toLocaleDateString('en-US');
}
