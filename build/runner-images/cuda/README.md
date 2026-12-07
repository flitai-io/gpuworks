# CUDA runner releases

## H20 hardware tag

The optional hardware field in the runner tag accepts `h20` for the Hopper H20
build. The generic CUDA 13.0 / SGLang 0.5.23 r2 tag already identifies a
different image. Reusing it would change the content of an immutable release.
The H20 field distinguishes the two digests while keeping both releases in
the GPUWorks runner repository. Model and deployment eligibility belong to
the inference template. Remove the hardware token only after every supported
H20 release and all template references to those tags have been retired.
