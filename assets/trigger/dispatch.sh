#!/bin/bash
# default herdgate trigger: dispatch the task named $1 through the thin CLI
exec herdgate dispatch "$1"
