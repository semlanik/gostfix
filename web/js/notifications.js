const Severity = {
    Normal: 1,
    Warning: 2,
    Critical: 3,
}

var toastTimer = null;

function showToast(severity, text) {
    var toast = $('#toast');
    if (!toast.length) {
        $('body').append('<div id="toast" class="toast hidden" role="alert"></div>');
        toast = $('#toast');
    }

    toast.text(text);

    toast.removeClass('normal');
    toast.removeClass('warning');
    toast.removeClass('critical');

    switch(severity) {
        case Severity.Warning:
            toast.addClass('warning');
            break
        case Severity.Critical:
            toast.addClass('critical');
            break
        case Severity.Normal:
        default:
            toast.addClass('normal');
            break
    }


    toast.removeClass('hidden');
    clearTimeout(toastTimer);
    // Else the timer of the toast before hides this one too early.
    toastTimer = setTimeout(function() {
        toast.addClass('hidden');
    }, severity === Severity.Normal ? 2000 : 5000);
}
