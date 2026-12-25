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
var mailbox = null;
var pageMax = 10;
var listRequest = null; // the newest request of the mail list, answers of older ones are ignored
var pendingMoves = 0; // requests that remove or restore a mail
var mailsMoved = false;
const emailRegex = /^(([^<>()\[\]\\.,;:\s@"]+(\.[^<>()\[\]\\.,;:\s@"]+)*)|(".+"))@((\[[0-9]{1,3}\.[0-9]{1,3}\.[0-9]{1,3}\.[0-9]{1,3}])|(([a-zA-Z\-0-9]+\.)+[a-zA-Z]{2,}))$/;
const emailEndRegex = /[;,\s]/g;

var folders = new Array();
var notifierSocket = null;

var toEmailList = new Array();
var toEmailIndex = 0;
var toEmailPreviousSelectionPosition = 0;

$(window).click(function(e){
    var target = $(e.target);
    var isDropDown = false;
    for (var i = 0; i < target.parents().length; i++) {
        isDropDown = target.parents()[i].classList.contains('dropbtn');
        if (isDropDown) {
            break;
        }
    }
    if (!e.target.matches('.dropbtn') && !isDropDown) {
        $('.dropdown-content').hide();
    }
})

$(document).ready(function(){
    $.ajaxSetup({
        global: false,
        type: 'POST'
    });

    urlPaths = $(location).attr('pathname').split('/');
    if (urlPaths != null && urlPaths.length >= 2 && urlPaths[1] == 'm') {
        mailbox = urlPaths[2];
    } else {
        mailbox = null;
    }

    $(window).bind('hashchange', onHashChanged);
    onHashChanged();
    loadFolders();
    loadStatusLine();

    $('#mailNewButton').click(mailNew);
    connectNotifier();

    $('#toEmailField').on('input', toEmailFieldChanged);
    $('#toEmailField').keydown(function(e){
        var actualText = $('#toEmailField').val();
        const selectionPosition = e.target.selectionStart;
        switch(e.keyCode) {
            case 8:
                if (toEmailPreviousSelectionPosition == 0 && e.target.selectionStart == 0
                    && toEmailList.length > 0 && $('#toEmailList').children().length > 1) {
                        removeToEmail($('#toEmailList').children()[$('#toEmailList').children().length - 2].id, toEmailList[toEmailList.length - 1]);
                    }
            break;
            case 13:
            case 9:
                addToEmail(actualText.slice(0, selectionPosition));
                $('#toEmailField').val(actualText.slice(selectionPosition + 1, actualText.length));
                break;
        }
        toEmailPreviousSelectionPosition = e.target.selectionStart;
    })

    resetSelectionList();
})

function toEmailFieldChanged(e) {
    const selectionPosition = e.target.selectionStart - 1;
    var actualText = $('#toEmailField').val();

    if (actualText.length <= 0 || selectionPosition < 0) {
        return;
    }

    var lastChar = actualText[selectionPosition];
    if (emailEndRegex.test(lastChar)) {
        addToEmail(actualText.slice(0, selectionPosition));
        $('#toEmailField').val(actualText.slice(selectionPosition + 1, actualText.length));
    }
}

function addToEmail(toEmail) {
    if (toEmail.length <= 0) {
        return;
    }
    var style = emailRegex.test(toEmail) ? 'valid' : 'invalid';
    // Only as text: the address may be anything that was pasted.
    const id = 'toEmail' + toEmailIndex;
    const remove = $('<img class="iconBtn" style="height: 12px; margin: auto;" src="/assets/cross.svg"/>');
    remove.on('click', function() { removeToEmail(id, toEmail); });
    $('<div class="toEmail"></div>').addClass(style).attr('id', id).text(toEmail).append(remove).insertBefore('#toEmailField');
    toEmailIndex++;
    toEmailList.push(toEmail);
    checkSendDisabled();
}

function removeToEmail(id, email) {
    const index = toEmailList.indexOf(email);
    if (index >= 0) {
        toEmailList.splice(index, 1);
        checkSendDisabled();
    }

    $('#' + id).remove();
}

function checkSendDisabled() {
    if (toEmailList.length > 0) {
        $('#sendButton').removeClass('disabled');
    } else {
        $('#sendButton').addClass('disabled');
    }
}

function mailNew(e) {
    window.location.hash = currentFolder + currentPage + '/mailNew';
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
    if (mailId != "") {
        $.ajax({
            url: '/mail/' + mailId,
            type: 'GET',
            success: function(result, textStatus, jqXHR) {
                currentMail = mailId;
                // A locked mail stays unread.
                if (jqXHR.getResponseHeader('X-Mail-Locked') != 'true') {
                    if ($('#readListIcon'+mailId)) {
                        $('#readListIcon'+mailId).attr('src', '/assets/read.svg');
                    }
                    $('#mail'+mailId).removeClass('unread');
                    $('#mail'+mailId).addClass('read');
                }
                $('#mailDetails').html(result);
                setDetailsVisible(true);
                checkMailUnread();
            },
            error: function(jqXHR, textStatus, errorThrown) {
                $('#mailDetails').html(textStatus);
                setDetailsVisible(true);
                showToast(Severity.Critical, 'Unable to open mail: ' + errorThrown + ' ' + textStatus);
            }
        });
    }
}

function updateFolderStat(stat) {
    var folder = stat.folder
    if (stat.unread > 0) {
        $('#folderStats'+folder).text(stat.unread);
        $('#folder'+folder).addClass('unread');
    } else {
        $('#folder'+folder).removeClass('unread');
        $('#folderStats'+folder).text("");
    }
}

function loadFolders() {
    if (mailbox === null) {
        return
    }

    $.ajax({
        url: '/m/' + mailbox + '/folders',
        success: function(result) {
            var folderList = jQuery.parseJSON(result);
            $('#folders').html(folderList.html);
            for(var i = 0; i < folderList.folders.length; i++) {
                var folder = folderList.folders[i].name;
                folders.push(folder);
                updateFolderStat(folderList.stats[i])
            }
        },
        error: function(jqXHR, textStatus, errorThrown) {
            showToast(Severity.Critical, 'Unable to update folder list: ' + errorThrown + ' ' + textStatus);
        }
    });
}

function folderStat(folder) {
    if (mailbox === null) {
        return
    }

    $.ajax({
        url: '/m/' + mailbox + '/folderStat',
        data: {
            folder: folder
        },
        success: function(result) {
            var stat = jQuery.parseJSON(result);
            updateFolderStat(stat)
        },
        error: function(jqXHR, textStatus, errorThrown) {
            showToast(Severity.Critical, 'Unable to update folder list: ' + errorThrown + ' ' + textStatus);
        }
    });
}

function closeDetails() {
    window.location.hash = currentFolder + currentPage;
}

function closeMailNew() {
    window.location.hash = currentFolder + currentPage;
}

function loadStatusLine() {
    if (mailbox === null) {
        return
    }

    $.ajax({
        url: '/m/' + mailbox + '/statusLine',
        success: function(result) {
            $('#statusLine').html(result);
        },
        error: function(jqXHR, textStatus, errorThrown) {
            showToast(Severity.Critical, 'Unable to load status line: ' + errorThrown + ' ' + textStatus);
        }
    });
}

function localDate(elementToChange, timestamp) {
    var today = new Date();
    var date = new Date(timestamp * 1000);

    dateString = '';
    if (today.getDate() == date.getDate()
        && today.getMonth() == date.getMonth()
        && today.getFullYear() == date.getFullYear()) {
            dateString = date.toLocaleTimeString('en-US');
    } else if (today.getFullYear() == date.getFullYear()) {
        const options = { day: 'numeric', month: 'short' };
        dateString = date.toLocaleDateString('en-US', options);
    } else {
        dateString = date.toLocaleDateString('en-US');
    }

    $('#'+elementToChange).text(dateString);
}

function setRead(mailId, read) {
    $.ajax({
        url: '/mail/'+mailId,
        type: 'PATCH',
        data: {read: read},
        success: function(result) {
            if (read) {
                if ($('#readIcon'+mailId)) {
                    $('#readIcon'+mailId).attr('src', '/assets/read.svg');
                }
                if ($('#readListIcon'+mailId)) {
                    $('#readListIcon'+mailId).attr('src', '/assets/read.svg');
                }
                $('#mail'+mailId).removeClass('unread');
                $('#mail'+mailId).addClass('read');
            } else {
                if ($('#readIcon'+mailId)) {
                    $('#readIcon'+mailId).attr('src', '/assets/unread.svg');
                }
                if ($('#readListIcon'+mailId)) {
                    $('#readListIcon'+mailId).attr('src', '/assets/unread.svg');
                }
                $('#mail'+mailId).removeClass('read');
                $('#mail'+mailId).addClass('unread');
            }
            checkMailUnread();
        },
        error: function(jqXHR, textStatus, errorThrown) {
        }
    });
}

function toggleRead(mailId) {
    var read = $('#mail'+mailId).hasClass('read');
    setRead(mailId, !read);
}

function removeMail(mailId, callback) {
    var method = 'PATCH';
    var data = { trash: 'true' };
    if (currentFolder == 'Trash') {
        method = 'DELETE';
        data = null;
    }
    pendingMoves++;
    $.ajax({
        url: '/mail/'+mailId,
        type: method,
        data: data,
        success: function() {
            removeFromSelectionList(mailId);
            $('#mail'+mailId).remove();
            if (callback) {
                callback(mailId);
            }
            moveFinished(true);
        },
        error: function(jqXHR, textStatus, errorThrown) {
            showToast(Severity.Critical, 'Unable to remove mail: ' + errorThrown + ' ' + textStatus);
            moveFinished(false);
        }
    });
}

function restoreMail(mailId, callback) {
    pendingMoves++;
    $.ajax({
        url: '/mail/'+mailId,
        type: 'PATCH',
        data: {trash: 'false'},
        success: function() {
            if (currentFolder == 'Trash') {
                $('#mail'+mailId).remove();
                removeFromSelectionList(mailId);
            }
            if (callback) {
                callback();
            }
            moveFinished(true);
        },
        error: function(jqXHR, textStatus, errorThrown) {
            showToast(Severity.Critical, 'Unable to restore mail: ' + errorThrown + ' ' + textStatus);
            moveFinished(false);
        }
    });
}

// Many mails can be moved at once, the list is loaded when the last request is finished.
function moveFinished(success) {
    if (success) {
        mailsMoved = true;
    }
    pendingMoves--;
    if (pendingMoves > 0 || !mailsMoved) {
        return;
    }
    mailsMoved = false;
    if (listRequest !== null) {
        updateMailList(listRequest.folder, listRequest.page, true);
    }
}

function downloadAttachment(attachmentId, filename) {
    $.ajax({
        url: '/attachment/' + attachmentId,
        type: 'GET',
        xhrFields: {
            responseType: 'blob'
        },
        success: function (data) {
            // Ah-ha-ha-ha html and web is piece of shit full of hacks...
            var a = document.createElement('a');
            var url = window.URL.createObjectURL(data);
            a.href = url;
            a.download = filename;
            document.body.append(a);
            a.click();
            a.remove();
            window.URL.revokeObjectURL(url);
        },
        error: function(jqXHR, textStatus, errorThrown) {
            if (jqXHR.status == 423) {
                showToast(Severity.Critical, 'The attachment is encrypted. Sign in again, or open the settings and enter your recovery key.');
                return;
            }
            showToast(Severity.Critical, 'Unable to download attachment: ' + errorThrown + ' ' + textStatus);
        }
    });
}

function setDetailsVisible(visible) {
    if (visible) {
        $('#mailDetails').show();
        $('#mailList').css({pointerEvents: 'none'});
    } else {
        currentMail = '';
        $('#mailDetails').hide();
        $('#mailDetails').html('');
        $('#mailList').css({pointerEvents: 'auto'});
    }
}

function setMailNewVisible(visible) {
    if (visible) {
        $('#mailNew').show();
        $('#mailList').css({pointerEvents: 'none'});
    } else {
        currentMail = '';
        $('#mailNew').hide();
        $('#mailList').css({pointerEvents: 'auto'});
    }

    while (toEmailList.length > 0 && $('#toEmailList').children().length > 1) {
        removeToEmail($('#toEmailList').children()[$('#toEmailList').children().length - 2].id, toEmailList[toEmailList.length - 1]);
    }
    toEmailList = new Array();
    $('#newMailEditor').val('');
    $('#newMailSubject').val('');
    $('#newMailTo').val('');
    $('#toEmailField').val('');
}

function updateMailList(folder, page, keepSelection) {
    if (mailbox === null) {
        return
    }

    if (folder == '') {
        if ($('#mailList')) {
            $('#mailList').html('Unable to load message list');
        }
        return;
    }

    var request = {folder: folder, page: page};
    listRequest = request;
    $.ajax({
        url: '/m/' + mailbox + '/mailList',
        data: {
            folder: folder,
            page: page
        },
        success: function(result) {
            if (listRequest !== request) {
                return;
            }
            var data = jQuery.parseJSON(result);
            pageMax = Math.max(0, Math.ceil(data.total/50) - 1);
            if (page > pageMax) {
                // Keeps an opened mail in the address, and Back doesn't lead to the missing page
                history.replaceState(null, '', window.location.hash.replace(/^#[a-zA-Z]+\d*/, '#' + folder + pageMax));
                updateMailList(folder, pageMax, keepSelection);
                return;
            }

            if ($('#mailList')) {
                $('#mailList').html(data.html);
            }
            currentFolder = folder;
            enableRestoreFunctionality();
            currentPage = page;
            var selected = keepSelection ? selectionList : [];
            resetSelectionList();
            for (var i = 0; i < selected.length; ++i) {
                if ($('#mail'+selected[i]).length > 0) {
                    addToSelectionList(selected[i]);
                }
            }

            if ($('#currentPageIndex')) {
                $('#currentPageIndex').text(currentPage + 1);
            }
            if ($('#totalPageCount')) {
                $('#totalPageCount').text(pageMax + 1);
            }
        },
        error: function(jqXHR, textStatus, errorThrown) {
            if (listRequest !== request) {
                return;
            }
            listRequest = null; // the next change of the address loads again
            if ($('#mailList')) {
                $('#mailList').html('Unable to load message list');
            }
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

function toggleDropDown(dd) {
    $('#'+dd).toggle();
}

function sendNewMail(force) {
    if (mailbox === null) {
        return
    }

    if (toEmailList.length <= 0) {
        return;
    }

    if (!force) {
        //TODO: Check if subject or body empty and display popup here
        // return
    }

    var composedEmailString = toEmailList[0];
    for (var i = 1; i < toEmailList.length; i++) {
        composedEmailString += "," + toEmailList[i];
    }

    $('#newMailTo').val(composedEmailString);
    var formValue = $('#mailNewForm').serialize();
    $.ajax({
        url: '/m/' + mailbox + '/sendNewMail',
        data: formValue,
        success: function() {
            $('#newMailEditor').val('');
            $('#newMailSubject').val('');
            $('#newMailTo').val('');
            closeMailNew();
            showToast(Severity.Normal, 'Email succesfully send');
        },
        error: function(jqXHR, textStatus, errorThrown) {
            showToast(Severity.Critical, 'Unable to send email: ' + errorThrown + ' ' + textStatus);
        }
    });
}

function logout() {
    window.location.href = '/logout';
}

function settings() {
    window.location.href = '/settings';
}

function connectNotifier() {
    if (notifierSocket != null) {
        return;
    }

    var protocol = window.location.protocol  !== 'https:' ? 'ws://' : 'wss://';
    notifierSocket = new WebSocket(protocol + window.location.host + '/m/' + mailbox + '/notifierSubscribe');
    notifierSocket.onmessage = function (ev) {
        jsonData = JSON.parse(ev.data);
        switch (jsonData.type) {
        case 'mail':
            if (currentFolder == jsonData.data.folder) {
                $('#mailList').prepend(jsonData.data.html);
            }
            break;
        case 'stats':
            for (var i = 0; i < jsonData.data.length; i++) {
                var folder = jsonData.data[i].folder
                var unread = jsonData.data[i].unread
                if (unread > 0) {
                    $('#folderStats'+folder).text(unread);
                    $('#folder'+folder).addClass('unread');
                } else {
                    $('#folder'+folder).removeClass('unread');
                    $('#folderStats'+folder).text("");
                }
            }
        }
    }
}

$(window).on('beforeunload', function(){
    if (notifierSocket != null) {
        notifierSocket.close();
        notifierSocket = null;
    }
});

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
            $('#multiActionsRead').attr('src', '/assets/unread.svg');
            return true;
        }
    }
    $('#multiActionsRead').attr('src', '/assets/read.svg');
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
        $('#multiActionsRestore').css('display', 'block');
        $('[id^="restoreListIcon"]').css('display', 'block');
    } else {
        $('#multiActionsRestore').css('display', 'none');
        $('[id^="restoreListIcon"]').css('display', 'none');
    }
}
