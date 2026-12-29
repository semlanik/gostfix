/*
 * MIT License
 *
 * Copyright (c) 2020 Alexey Edelev <semlanik@gmail.com>
 *
 * This file is part of gostfix project https://git.semlanik.org/semlanik/gostfix
 *
 * Permission is hereby granted, free of charge, to any person obtaining a copy of this
 * software and associated documentation files (the "Software"), to deal in the Software
 * without restriction, including without limitation the rights to use, copy, modify,
 * merge, publish, distribute, sublicense, and/or sell copies of the Software, and
 * to permit persons to whom the Software is furnished to do so, subject to the following
 * conditions:
 *
 * The above copyright notice and this permission notice shall be included in all copies
 * or substantial portions of the Software.
 *
 * THE SOFTWARE IS PROVIDED "AS IS", WITHOUT WARRANTY OF ANY KIND, EXPRESS OR IMPLIED,
 * INCLUDING BUT NOT LIMITED TO THE WARRANTIES OF MERCHANTABILITY, FITNESS FOR A PARTICULAR
 * PURPOSE AND NONINFRINGEMENT. IN NO EVENT SHALL THE AUTHORS OR COPYRIGHT HOLDERS BE LIABLE
 * FOR ANY CLAIM, DAMAGES OR OTHER LIABILITY, WHETHER IN AN ACTION OF CONTRACT, TORT OR
 * OTHERWISE, ARISING FROM, OUT OF OR IN CONNECTION WITH THE SOFTWARE OR THE USE OR OTHER
 * DEALINGS IN THE SOFTWARE.
 */

var currentFolder = '';
var currentPage = 0;
var currentMail = '';
var mailbox = null; // its number in the address
var mailboxAddress = '';
var canSend = true; // false if the mailbox only receives
var maxMailSize = 0; // bytes
var pageMax = 10;
var listRequest = null; // the newest request of the mail list, answers of older ones are ignored
var pendingMoves = 0; // requests that remove or restore a mail
var moves = newMoves(); // what the requests of pendingMoves did
var trashTotal = 0; // mails in the trash, on all pages
var emptyingTrash = false;
var trashQuestion = null; // what the popup asks: {total, scope}
var trashRequest = null; // the question for emptying the trash that is being loaded
var mailRequest = null; // the mail that is being opened, answers for others are ignored
const emailRegex = /^(([^<>()\[\]\\.,;:\s@"]+(\.[^<>()\[\]\\.,;:\s@"]+)*)|(".+"))@((\[[0-9]{1,3}\.[0-9]{1,3}\.[0-9]{1,3}\.[0-9]{1,3}])|(([a-zA-Z\-0-9]+\.)+[a-zA-Z]{2,}))$/;
const emailEndRegex = /[;,\s]/;

var recipientFields = {to: newRecipientField('to'), cc: newRecipientField('cc')};
var recipientIndex = 0;
var draft = null; // the reply that the form shows next: {id, to, cc, subject, text}
var replyToId = ''; // the mail that the form answers

$(document).ready(function(){
    urlPaths = window.location.pathname.split('/');
    if (urlPaths != null && urlPaths.length >= 2 && urlPaths[1] == 'm') {
        mailbox = urlPaths[2];
        sessionStorage.setItem('mailbox', mailbox); // for the settings
    } else {
        mailbox = null;
    }

    $('#mailNewButton').on('click', mailNew);

    Object.values(recipientFields).forEach(initRecipientField);

    resetSelectionList();
    // Everything else needs the address of the mailbox.
    loadStatusLine(mailbox).then(openMailbox);
})

function openMailbox(account) {
    if (account === null) {
        $('#mailList').text('Unable to load message list');
        return;
    }
    if (account.mailboxes[mailbox] === undefined) {
        if (mailbox !== '0') { // else it would load for ever
            window.location.href = '/m/0';
        }
        return;
    }
    mailboxAddress = account.mailboxes[mailbox];
    maxMailSize = account.maxMailSize;
    canSend = !account.receiveOnly.includes(mailboxAddress);
    sendingButton($('#mailNewButton'));
    $(window).on('hashchange', onHashChanged);
    onHashChanged();
    loadFolders();

    api.subscribe(mailboxAddress, {
        connected: function(missed) {
            if (missed) {
                loadMissed();
            }
        },
        mail: showNewMail,
        stats: function(stats) { stats.forEach(updateFolderStat); }
    });
}

// Nobody tells the page what happened while it wasn't connected.
function loadMissed() {
    loadFolders(api.background);
    if (listRequest !== null) {
        updateMailList(listRequest.folder, listRequest.page, true, api.background);
    }
}

function showNewMail(mail) {
    if (currentFolder != mail.folder) {
        return;
    }
    var row = $('#mail' + mail.id);
    if (row.length > 0) { // the list was loaded after the mail came
        row.replaceWith(mailRow(mail));
        $('#mailCheckbox' + mail.id).prop('checked', selectionList.includes(mail.id));
        return;
    }
    $('#mailList .empty').remove();
    $('#mailList').prepend(mailRow(mail));
}

function newRecipientField(name) {
    return {name: name, input: '#' + name + 'EmailField', recipients: [], previousPosition: 0};
}

function initRecipientField(field) {
    $(field.input).on('input', function(e) { recipientsChanged(field, e); });
    $(field.input).on('keydown', function(e) { recipientKeyDown(field, e); });
}

function recipientKeyDown(field, e) {
    const text = $(field.input).val();
    const position = e.target.selectionStart;
    switch (e.keyCode) {
        case 8:
            if (field.previousPosition == 0 && position == 0 && field.recipients.length > 0) {
                removeRecipient(field, field.recipients[field.recipients.length - 1].id);
            }
            break;
        case 13:
        case 9:
            $(field.input).val(text.slice(position));
            addRecipients(field, text.slice(0, position));
            break;
    }
    field.previousPosition = e.target.selectionStart;
}

function recipientsChanged(field, e) {
    const position = e.target.selectionStart - 1;
    const text = $(field.input).val();
    if (position >= 0 && emailEndRegex.test(text[position])) {
        $(field.input).val(text.slice(position + 1));
        addRecipients(field, text.slice(0, position));
    }
    checkSendDisabled();
}

function addRecipient(field, address) {
    if (address.length <= 0) {
        return;
    }
    const style = emailRegex.test(address) ? 'valid' : 'invalid';
    // Only as text: the address may be anything that was pasted.
    const id = field.name + 'Email' + recipientIndex;
    recipientIndex++;
    const remove = $('<button type="button" class="iconBtn" title="Remove" aria-label="Remove"><span class="icon icon-close"></span></button>');
    remove.on('click', function() { removeRecipient(field, id); });
    $('<div class="chip"></div>').addClass(style).attr('id', id).append($('<span class="cut"></span>').text(address)).append(remove).insertBefore(field.input);
    field.recipients.push({id: id, address: address});
    checkSendDisabled();
}

function removeRecipient(field, id) {
    field.recipients = field.recipients.filter(function(recipient) { return recipient.id != id; });
    $('#' + id).remove();
    checkSendDisabled();
}

// Lists are pasted.
function addRecipients(field, text) {
    text.split(emailEndRegex).forEach(function(address) { addRecipient(field, address); });
}

// An address may be typed without a separator behind it.
function addTypedRecipients(field) {
    const text = $(field.input).val();
    $(field.input).val('');
    addRecipients(field, text);
}

function clearRecipients(field) {
    field.recipients.forEach(function(recipient) { removeRecipient(field, recipient.id); });
    $(field.input).val('');
}

function addressesOf(field) {
    return field.recipients.map(function(recipient) { return recipient.address; });
}

function checkSendDisabled() {
    const to = recipientFields.to;
    $('#sendButton').prop('disabled', !canSend || to.recipients.length <= 0 && $(to.input).val().trim() == '');
}

// sendingButton disables a button that starts a new mail if the address only receives.
function sendingButton(button) {
    return canSend ? button : button.prop('disabled', true)
        .attr('title', "This address can't send mail. You can turn it on in the settings.");
}

function mailNew(e) {
    draft = null;
    const hash = '#' + currentFolder + currentPage + '/mailNew';
    if (window.location.hash == hash) { // a reply is open, and no hashchange comes
        setMailNewVisible(true);
        return;
    }
    window.location.hash = hash;
}

// replyToMail shows the form with a reply. The opened mail is in the address.
function replyToMail(answer, all) {
    draft = {
        id: answer.mail.id,
        to: answer.replyTo,
        cc: all ? answer.replyAllCc : [],
        subject: /^re:/i.test(answer.mail.subject) ? answer.mail.subject : 'Re: ' + answer.mail.subject,
        text: quoteOf(answer),
    };
    window.location.hash = window.location.hash.split('/')[0] + '/mailNew';
}

function quoteOf(answer) {
    const text = answer.plainText.trimEnd();
    if (text == '') {
        return '';
    }
    const date = new Date(Number(answer.mail.date) * 1000).toLocaleString('en-US',
        {year: 'numeric', month: 'short', day: 'numeric', hour: '2-digit', minute: '2-digit', hourCycle: 'h23'});
    const lines = text.split(/\r\n|\r|\n/).map(function(line) {
        return (line == '' || line[0] == '>' ? '>' : '> ') + line;
    });
    return '\n\nOn ' + date + ', ' + answer.mail.from + ' wrote:\n' + lines.join('\n');
}

function showDraft() {
    const reply = draft;
    replyToId = reply.id;
    $('#mailNewTitle').text('Reply');
    reply.to.forEach(function(address) { addRecipient(recipientFields.to, address); });
    reply.cc.forEach(function(address) { addRecipient(recipientFields.cc, address); });
    $('#newMailSubject').val(reply.subject);
    $('#newMailEditor').val(reply.text);
    const editor = $('#newMailEditor')[0];
    editor.focus();
    editor.setSelectionRange(0, 0);
}

function mailOpen(id) {
    window.location.hash = currentFolder + currentPage + '/' + id;
}

function openFolder(folder) {
    resetSelectionList();
    window.location.hash = folder;
}

function onHashChanged() {
    var hashLocation = window.location.hash;
    if (hashLocation == '') {
        setDetailsVisible(false);
        openFolder('Inbox');
        return;
    }

    hashRegex = /^#([a-zA-Z]+)(\d*)\/?([A-Fa-f\d]*)/g;
    hashParts = hashRegex.exec(hashLocation);
    if (hashParts === null) {
        setDetailsVisible(false);
        openFolder('Inbox');
        return;
    }
    page = 0;
    if (hashParts.length >= 3 && hashParts[2] != '') {
        page = parseInt(hashParts[2]);
        if (typeof page != 'number' || page > pageMax || page < 0) {
            page = 0;
        }
    }

    // currentFolder and currentPage are the old ones while a list is loading.
    if (hashParts.length >= 2 && hashParts[1] != '' && (listRequest === null || hashParts[1] != listRequest.folder || page != listRequest.page)) {
        updateMailList(hashParts[1], page);
    }

    if (hashParts.length >= 4 && hashParts[3] != "" && hashParts[3] != '/mailNew') {
        if (currentMail != hashParts[3]) {
            requestMail(hashParts[3]);
        }
    } else {
        setDetailsVisible(false);
    }

    hashParts = hashLocation.split('/');
    if (hashParts.length == 2 && hashParts[1] == 'mailNew') {
        setMailNewVisible(true);
    } else {
        setMailNewVisible(false);
    }
}

function requestMail(mailId) {
    if (mailId == "") {
        return;
    }
    const request = mailRequest = {id: mailId};
    api.mail.getMail({id: mailId}).then(function(answer) {
        // A locked mail stays unread.
        if (!answer.locked) {
            setReadIcon('#readListIcon'+mailId, true);
            $('#mail'+mailId).removeClass('unread');
            $('#mail'+mailId).addClass('read');
        }
        checkMailUnread();
        if (mailRequest !== request) { // closed or deleted meanwhile
            return;
        }
        currentMail = mailId;
        $('#mailDetails').empty().append(drawDetails(answer));
        setDetailsVisible(true);
    }, function(error) {
        if (mailRequest !== request) {
            return;
        }
        const text = api.failure(error).text;
        $('#mailDetails').text(text);
        setDetailsVisible(true);
        showToast(Severity.Critical, 'Unable to open mail: ' + text);
    });
}

function updateFolderStat(stat) {
    var folder = stat.folder
    if (folder == 'Trash') {
        setTrashTotal(stat.total);
    }
    if (stat.unread > 0) {
        $('#folderStats'+folder).text(stat.unread);
        $('#folder'+folder).addClass('unread');
    } else {
        $('#folder'+folder).removeClass('unread');
        $('#folderStats'+folder).text("");
    }
}

function loadFolders(options) {
    if (mailbox === null) {
        return
    }

    api.mail.listFolders({mailbox: mailboxAddress}, options).then(function(answer) {
        $('#folders').empty().append(drawFolders(answer.folders));
        markCurrentFolder();
    }, function(error) {
        showToast(Severity.Critical, 'Unable to update folder list: ' + api.failure(error).text);
    });
}

function closeDetails() {
    window.location.hash = currentFolder + currentPage;
}

function closeMailNew() {
    window.location.hash = currentFolder + currentPage;
}

function setReadIcon(icon, read) {
    $(icon).removeClass(read ? 'icon-unread' : 'icon-read');
    $(icon).addClass(read ? 'icon-read' : 'icon-unread');
}

function setRead(mailId, read) {
    api.mail.updateMail({id: mailId, read: read}).then(function() {
        setReadIcon('#readIcon'+mailId, read);
        setReadIcon('#readListIcon'+mailId, read);
        $('#mail'+mailId).removeClass(read ? 'unread' : 'read');
        $('#mail'+mailId).addClass(read ? 'read' : 'unread');
        checkMailUnread();
    }, function(error) {
        showToast(Severity.Critical, 'Unable to change the read state: ' + api.failure(error).text);
    });
}

function toggleRead(mailId) {
    var read = $('#mail'+mailId).hasClass('read');
    setRead(mailId, !read);
}

function removeMail(mailId, callback) {
    pendingMoves++;
    const kind = currentFolder == 'Trash' ? 'deleted' : 'trashed'; // the folder may change before the answer
    const request = kind == 'deleted' ? api.mail.deleteMail({id: mailId}) : api.mail.updateMail({id: mailId, trash: true});
    request.then(function() {
        removeFromSelectionList(mailId);
        $('#mail'+mailId).remove();
        if (callback) {
            callback(mailId);
        }
        moveFinished(kind);
    }, function(error) {
        const failure = api.failure(error);
        moveFinished(kind, failure.text);
        if (failure.reason == 'TRASH_CHANGED') { // it was restored elsewhere
            closeTrashMail(mailId);
            if (listRequest !== null && listRequest.folder == 'Trash') {
                updateMailList('Trash', listRequest.page, true);
            }
        }
    });
}

function restoreMail(mailId, callback) {
    pendingMoves++;
    api.mail.updateMail({id: mailId, trash: false}).then(function() {
        if (currentFolder == 'Trash') {
            $('#mail'+mailId).remove();
            removeFromSelectionList(mailId);
        }
        if (callback) {
            callback();
        }
        moveFinished('restored');
    }, function(error) {
        moveFinished('restored', api.failure(error).text);
    });
}

function newMoves() {
    return {deleted: {done: 0, failed: 0}, trashed: {done: 0, failed: 0}, restored: {done: 0, failed: 0}, error: ''};
}

// Many mails can be moved at once: the list is loaded and the toast is shown when the
// last request is finished. error is the reason, undefined after a success.
function moveFinished(kind, error) {
    if (error === undefined) {
        moves[kind].done++;
    } else {
        moves[kind].failed++;
        moves.error = error;
    }
    pendingMoves--;
    if (pendingMoves > 0) {
        return;
    }
    const finished = moves;
    moves = newMoves();
    showMoves(finished);
    if (finished.deleted.done + finished.trashed.done + finished.restored.done > 0 && listRequest !== null) {
        updateMailList(listRequest.folder, listRequest.page, true);
    }
}

function mailCount(number) {
    return number + (number == 1 ? ' mail' : ' mails');
}

// One toast for everything: a second one would hide the failures.
function showMoves(finished) {
    const done = [], failed = [];
    const addDone = function(number, text) {
        if (number > 0) {
            done.push(mailCount(number) + text);
        }
    };
    const addFailed = function(number, action) {
        if (number > 0) {
            failed.push('Unable to ' + action + ' ' + (number == 1 ? 'mail' : mailCount(number)));
        }
    };
    addDone(finished.deleted.done, ' deleted');
    addDone(finished.trashed.done, ' moved to trash');
    addDone(finished.restored.done, ' restored');
    addFailed(finished.deleted.failed + finished.trashed.failed, 'remove');
    addFailed(finished.restored.failed, 'restore');

    const texts = [];
    if (done.length > 0) {
        texts.push(done.join(', '));
    }
    if (failed.length > 0) {
        texts.push(failed.join(', ') + ': ' + finished.error);
    }
    showToast(failed.length > 0 ? Severity.Critical : Severity.Normal, texts.join('. '));
}

function setTrashTotal(total) {
    trashTotal = total;
    $('#emptyTrashButton').prop('disabled', emptyingTrash || trashTotal == 0);
    // The server checks it, too: it also knows if other mails have the same number.
    if (trashQuestion !== null && trashQuestion.total != total && $('#emptyTrashDialog')[0].open) {
        closeEmptyTrash();
        showToast(Severity.Critical, 'The trash has changed meanwhile, nothing was deleted');
    }
}

// The question is about the mails that the server has now, not those of the list.
function openEmptyTrash() {
    if (trashRequest !== null) { // a double click
        return;
    }
    const request = trashRequest = {};
    api.mail.getTrash({mailbox: mailboxAddress}).then(function(answer) {
        if (trashRequest !== request) { // another folder was opened
            return;
        }
        trashRequest = null;
        if (emptyingTrash || $('#emptyTrashDialog')[0].open) {
            return;
        }
        trashQuestion = null; // Escape closes the popup without closeEmptyTrash
        setTrashTotal(answer.total);
        if (answer.total == 0) {
            updateMailList('Trash', currentPage, true); // listRequest is null if the list failed
            return;
        }
        trashQuestion = {total: answer.total, scope: answer.scope};
        $('#emptyTrashText').text(answer.total == 1
            ? 'The mail in the trash of ' + mailboxAddress + ' will be deleted forever.'
            : 'All ' + mailCount(answer.total) + ' in the trash of ' + mailboxAddress + ' will be deleted forever, on all pages.');
        $('#emptyTrashDialog')[0].showModal();
    }, function(error) {
        if (trashRequest !== request) {
            return;
        }
        trashRequest = null;
        showToast(Severity.Critical, 'Unable to empty the trash: ' + api.failure(error).text);
    });
}

function closeEmptyTrash() {
    trashQuestion = null;
    $('#emptyTrashDialog')[0].close();
}

function emptyTrash() {
    if (trashQuestion === null) {
        return;
    }
    const scope = trashQuestion.scope;
    closeEmptyTrash();
    emptyingTrash = true;
    setTrashTotal(trashTotal);
    api.mail.emptyTrash({mailbox: mailboxAddress, scope: scope}).then(function(answer) {
        const texts = [mailCount(answer.deleted) + ' deleted'];
        if (answer.incomplete) {
            texts.push('Unable to delete the others');
        }
        if (answer.filesLeft > 0) {
            texts.push('Unable to remove ' + answer.filesLeft + (answer.filesLeft == 1 ? ' attachment' : ' attachments') + ' from the server yet');
        }
        showToast(texts.length > 1 ? Severity.Critical : Severity.Normal, texts.join('. '));
        trashEmptied();
    }, function(error) {
        showToast(Severity.Critical, 'Unable to empty the trash: ' + api.failure(error).text);
        trashEmptied();
    });
}

// After a failure some mails may be deleted or restored, too. So the opened one is
// always closed: reading it again to find out would mark it as read.
function trashEmptied() {
    emptyingTrash = false;
    setTrashTotal(trashTotal);
    closeTrashMail(openedTrashMail());
    if (listRequest !== null && listRequest.folder == 'Trash') {
        updateMailList('Trash', listRequest.page, true);
    }
}

// openedTrashMail returns the id in the address, so that it finds a mail that is
// still loading, too.
function openedTrashMail() {
    const parts = /^#Trash\d*\/([A-Fa-f\d]+)$/.exec(window.location.hash);
    return parts === null ? '' : parts[1];
}

function closeTrashMail(mailId) {
    if (mailId != '' && openedTrashMail() == mailId) {
        mailRequest = null;
        window.location.hash = window.location.hash.slice(1).split('/')[0];
    }
}

async function downloadAttachment(attachmentId, filename) {
    const parts = [];
    try {
        for await (const part of api.mail.downloadAttachment({id: attachmentId})) {
            parts.push(part.data);
        }
    } catch (error) {
        const failure = api.failure(error);
        showToast(Severity.Critical, failure.reason == 'MAIL_LOCKED'
            ? 'The attachment is encrypted. Sign in again, or enter your recovery key in the settings under Security.'
            : 'Unable to download attachment: ' + failure.text);
        return;
    }
    // Never with the type of the sender: the browser could open it as a page.
    var url = window.URL.createObjectURL(new Blob(parts, {type: 'application/octet-stream'}));
    var a = document.createElement('a');
    a.href = url;
    a.download = filename;
    document.body.append(a);
    a.click();
    a.remove();
    window.URL.revokeObjectURL(url);
}

function setDetailsVisible(visible) {
    if (visible) {
        $('#mailDetails').show();
        $('#mailList').css({visibility: 'hidden'});
    } else {
        currentMail = '';
        mailRequest = null;
        $('#mailDetails').hide();
        $('#mailDetails').empty();
        $('#mailList').css({visibility: 'visible'});
    }
}

function setMailNewVisible(visible) {
    if (visible) {
        $('#mailNew').show();
        $('#mailList').css({visibility: 'hidden'});
    } else {
        currentMail = '';
        $('#mailNew').hide();
        $('#mailList').css({visibility: 'visible'});
    }

    Object.values(recipientFields).forEach(clearRecipients);
    $('#newMailEditor').val('');
    $('#newMailSubject').val('');
    $('#mailNewTitle').text('New email');
    $('#mailNewNote').prop('hidden', canSend);
    replyToId = '';
    checkSendDisabled();
    if (visible && draft !== null) {
        showDraft();
    }
    draft = null; // also if the user left before the form opened
}

function updateMailList(folder, page, keepSelection, options) {
    if (mailbox === null) {
        return
    }

    if (folder == '') {
        $('#mailList').text('Unable to load message list');
        return;
    }

    if (folder != 'Trash') {
        trashRequest = null;
    }
    var request = {folder: folder, page: page};
    listRequest = request;
    api.mail.listMails({mailbox: mailboxAddress, folder: folder, page: page}, options).then(function(answer) {
        if (listRequest !== request) {
            return;
        }
        pageMax = Math.max(0, Math.ceil(answer.total / answer.pageSize) - 1);
        if (page > pageMax) { // the server has answered with the last page
            // Keeps an opened mail in the address, and Back doesn't lead to the missing page
            history.replaceState(null, '', window.location.hash.replace(/^#[a-zA-Z]+\d*/, '#' + folder + pageMax));
            page = request.page = pageMax;
        }

        $('#mailList').empty().append(drawMailList(answer.mails));
        currentFolder = folder;
        enableRestoreFunctionality();
        markCurrentFolder();
        currentPage = page;
        if (folder == 'Trash') {
            setTrashTotal(answer.total);
        }
        var selected = keepSelection ? selectionList : [];
        resetSelectionList();
        for (var i = 0; i < selected.length; ++i) {
            if ($('#mail'+selected[i]).length > 0) {
                addToSelectionList(selected[i]);
            }
        }

        $('#currentPageIndex').text(currentPage + 1);
        $('#totalPageCount').text(pageMax + 1);
    }, function(error) {
        if (listRequest !== request) {
            return;
        }
        listRequest = null; // the next change of the address loads again
        $('#mailList').text('Unable to load message list');
        if (api.failure(error).code == 'NOT_FOUND') {
            window.location.hash = 'Inbox0';
        }
    });
}

function nextPage() {
    var newPage = currentPage < (pageMax - 1) ? currentPage + 1 : pageMax;
    window.location.hash = currentFolder + newPage;
}

function prevPage() {
    var newPage = currentPage > 0 ? currentPage - 1 : 0;
    window.location.hash = currentFolder + newPage;
}

function sendNewMail(force) {
    if (mailbox === null) {
        return
    }

    Object.values(recipientFields).forEach(addTypedRecipients);
    if (recipientFields.to.recipients.length <= 0) {
        return;
    }

    if (!force) {
        //TODO: Check if subject or body empty and display popup here
        // return
    }

    const text = $('#newMailEditor').val();
    if (new TextEncoder().encode(text).length > maxMailSize) {
        showToast(Severity.Critical, 'The mail is too large');
        return;
    }

    api.mail.sendMail({mailbox: mailboxAddress, to: addressesOf(recipientFields.to), cc: addressesOf(recipientFields.cc), subject: $('#newMailSubject').val(), text: text, replyToId: replyToId}).then(function() {
        $('#newMailEditor').val('');
        $('#newMailSubject').val('');
        closeMailNew();
        showToast(Severity.Normal, 'Email succesfully send');
    }, function(error) {
        const failure = api.failure(error);
        showToast(Severity.Critical, failure.reason == 'MAIL_TOO_LARGE' ? 'The mail is too large' : 'Unable to send email: ' + failure.text);
    });
}

function toggleMailSelection(id) {
    var currentState = $('#mailCheckbox'+id).prop('checked')
    if (currentState) {
        addToSelectionList(id);
    } else {
        removeFromSelectionList(id);
    }
}

function toogleMailSelection() {
    var currentState = $('#selectAllCheckbox').prop('checked');
    currentState = !currentState;

    resetSelectionList();
    if (!currentState) {
        $('[id^="mailCheckbox"]').each(function() {
            addToSelectionList(this.id.replace('mailCheckbox', ''));
        })
    }
}

function removeSelection() {
    for (var i = 0; i < selectionList.length; ++i) {
        removeMail(selectionList[i], function(){});
    }
}

function restoreSelection() {
    for (var i = 0; i < selectionList.length; ++i) {
        restoreMail(selectionList[i], function(){});
    }
}

function toggleSelectionRead() {
    var read = checkMailUnread();
    for (var i = 0; i < selectionList.length; ++i) {
        setRead(selectionList[i], read);
    }
}

function checkMailUnread() {
    for (var i = 0; i < selectionList.length; ++i) {
        if ($('#mail'+selectionList[i]).hasClass('unread')) {
            setReadIcon('#multiActionsRead', false);
            return true;
        }
    }
    setReadIcon('#multiActionsRead', true);
    return false;
}

//Mail selection list operations
var selectionList = new Array();
function addToSelectionList(mailId) {
    const i = selectionList.indexOf(mailId);
    if (i >= 0) {
        return;
    }
    selectionList.push(mailId);
    $('#mailCheckbox'+mailId).prop('checked', true);
    $('#multiActionsControls').css('display', 'flex');
    $('#selectAllCheckbox').prop('checked', true);
    checkMailUnread();
}

function removeFromSelectionList(mailId) {
    const i = selectionList.indexOf(mailId);
    if (i < 0) {
        console.log('Mail with id ' + mailId + ' is not in list');
        return;
    }

    selectionList.splice(i, 1);
    $('#mailCheckbox'+mailId).prop('checked', false);
    if (selectionList.length <= 0) {
        $('#multiActionsControls').css('display', 'none');
        $('#selectAllCheckbox').prop('checked', false);
    }
    checkMailUnread();
}

function resetSelectionList() {
    for (var i = 0; i < selectionList.length; ++i) {
        $('#mailCheckbox'+selectionList[i]).prop('checked', false);
    }

    selectionList = new Array();
    $('#selectAllCheckbox').prop('checked', false);
    $('#multiActionsControls').css('display', 'none');
}

function enableRestoreFunctionality() {
    if (currentFolder == 'Trash') {
        $('#main').addClass('trash');
    } else {
        $('#main').removeClass('trash');
    }
}

function markCurrentFolder() {
    $('.folder').removeClass('current');
    if (currentFolder != '') {
        $('#folder'+currentFolder).addClass('current');
    }
}
