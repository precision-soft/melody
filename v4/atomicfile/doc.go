/* Package atomicfile replaces a file whole or not at all: Write goes through a temporary file beside the destination, fsynced, renamed over it and the directory fsynced, so a crash leaves the previous file or the new one and never a truncated one. */
package atomicfile
