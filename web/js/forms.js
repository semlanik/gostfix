const passwordRegex = /[A-Z0-9!"\#$%&'()*+,\-./:;<=>?@\[\\\]^_‘{|}~]/;
const fullNameRegex = /^[\w]+[\w ]*$/;

function initControls() {
    $('.field.password .iconBtn').on('click', function() {
        var input = $(this).parent().find('input');
        input.attr('type', input.attr('type') == 'password' ? 'text' : 'password');
    });
}

function addValidation(field, form, func) {
    func(field);
    $(field).on('input', function(e) {func(e.target, form)});
}

function validateForm(form) {
    if (form == null) {
        return false;
    }

    if ($(form).find('.field').hasClass('bad')) {
        $(form).find('.btn').prop('disabled', true);
        return false;
    }
    $(form).find('.btn').prop('disabled', false);
    return true;
}

function validatePassword(name, form) {
    var element = $(name);
    var fieldDiv = element.parent();
    if (element.val() != '') {
        fieldDiv.removeClass('bad');
        if (element.val().length < 8 || !passwordRegex.test(element.val())) {
            fieldDiv.addClass('weak');
        } else {
            fieldDiv.removeClass('weak');
        }
    } else {
        fieldDiv.removeClass('weak');
        fieldDiv.addClass('bad');
    }
    validateForm(form);
}

function validateFullName(name, form) {
    var element = $(name);
    var fieldDiv = element.parent();
    if (fullNameRegex.test(element.val())) {
        fieldDiv.removeClass('bad');
    } else {
        fieldDiv.addClass('bad');
    }
    validateForm(form);
}

function validateField(element, form) {
    var fieldDiv = element.parent();
    if (element.val() != '') {
        fieldDiv.removeClass('bad');
    } else {
        fieldDiv.addClass('bad');
    }
    validateForm(form);
}

//Email validation
const emailRegex = /^[a-zA-Z]+[\w\d\._-]*$/;
var emailInputTimer = null;
function validateEmail(name, form) {
    var element = $(name);
    var fieldDiv = element.parent();
    fieldDiv.addClass('bad');
    clearTimeout(emailInputTimer);
    validateForm(form);
    if (!emailRegex.test(element.val())) {
        return;
    }
    emailInputTimer = setTimeout(function() {
        const value = element.val();
        // The field stays bad until the server says that this name is free.
        api.registration.checkName({name: value}).then(function(answer) {
            if (answer.available && element.val() == value) {
                fieldDiv.removeClass('bad');
                validateForm(form);
            }
        }, function() {});
    }, 200);
}
