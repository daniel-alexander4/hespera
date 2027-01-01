' How long the parts of a piece of work on the drawing thread took. The TV stops
' the app after 3 seconds there, with the sound going on and the remote dead.
' Kept in m.steps: if that happens, "print m.steps" in the TV's console says
' which part it was in.

function StartSteps(what as string) as object
    return { what: what, timer: CreateObject("roTimespan"), parts: [], last: 0 }
end function

sub Took(steps as object, part as string)
    now = steps.timer.TotalMilliseconds()
    steps.parts.Push(part + " " + (now - steps.last).ToStr())
    steps.last = now
end sub

sub EndSteps(steps as object)
    line = SlowLine(steps.what, steps.parts, steps.timer.TotalMilliseconds())
    if line <> "" then print line
end sub
