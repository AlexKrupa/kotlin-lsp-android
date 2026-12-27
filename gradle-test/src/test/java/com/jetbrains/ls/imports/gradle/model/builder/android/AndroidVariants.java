package com.jetbrains.ls.imports.gradle.model.builder.android;

import java.util.ArrayList;
import java.util.List;
import java.util.Map;
import java.util.WeakHashMap;
import org.gradle.api.Action;
import org.gradle.api.Project;

public final class AndroidVariants {
    private static final Map<Project, List<Object>> VARIANTS = new WeakHashMap<>();

    public static List<Object> getAndroidVariants(Project project) {
        return VARIANTS.get(project);
    }

    public static void access$collectAndroidVariants(Project project) {
        List<Object> variants = new ArrayList<>();
        VARIANTS.put(project, variants);
        Object components = project.getExtensions().getByName("androidComponents");
        try {
            Object selector = components.getClass().getMethod("selector").invoke(components);
            Object all = selector.getClass().getMethod("all").invoke(selector);
            for (var method : components.getClass().getMethods()) {
                if (method.getName().equals("onVariants") && method.getParameterTypes()[1] == Action.class) {
                    method.invoke(components, all, (Action<Object>) variants::add);
                    return;
                }
            }
        } catch (ReflectiveOperationException e) {
            throw new IllegalStateException(e);
        }
    }
}
